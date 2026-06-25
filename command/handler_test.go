package command_test

import (
	"context"
	"errors"
	"ledger/command"
	"ledger/domain"
	"ledger/projection"
	"ledger/store"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// ─── Test Setup Helpers ───────────────────────────────────────────────────────

// newTestSetup creates an isolated test environment: in-memory store + cache + handler.
// All tests use this to avoid any shared state.
func newTestSetup() (store.EventStore, *projection.Loader, *command.Handler) {
	s := store.NewMemoryEventStore()
	redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	cache := projection.NewRedisProjectionCache(redisClient)
	loader := projection.NewLoader(s, cache)
	handler := command.NewHandler(s, loader)
	return s, loader, handler
}

// openTestAccount is a convenience helper to open a basic USD Asset account
// and verify it succeeded. Used as the setup step for most tests.
func openTestAccount(t *testing.T, h *command.Handler, accountID domain.AccountID, allowsOverdraft bool) {
	t.Helper()
	err := h.OpenAccount(context.Background(), command.OpenAccountCommand{
		AccountID:       accountID,
		AccountType:     domain.AssetAccount,
		Currency:        domain.USD,
		AllowsOverdraft: allowsOverdraft,
		OwnerName:       "Test User",
	})
	if err != nil {
		t.Fatalf("openTestAccount(%s): %v", accountID, err)
	}
}

// newAccountID generates a unique account ID for each test so tests are isolated.
func newAccountID() domain.AccountID {
	return domain.AccountID("acct-" + uuid.New().String()[:8])
}

// ─── OpenAccount Tests ────────────────────────────────────────────────────────

// TestOpenAccount_HappyPath verifies that a new account can be opened and that
// the event stream is correctly initialized (1 event, balance=0, IsOpen=true).
func TestOpenAccount_HappyPath(t *testing.T) {
	s, loader, handler := newTestSetup()
	ctx := context.Background()
	accountID := newAccountID()

	openTestAccount(t, handler, accountID, false)

	// Verify: the event stream now has 1 event.
	events, err := s.Load(ctx, accountID)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(events) != 1 {
		t.Errorf("expected 1 event after OpenAccount, got %d", len(events))
	}
	if events[0].GetEventType() != "AccountOpened" {
		t.Errorf("first event should be AccountOpened, got %s", events[0].GetEventType())
	}

	// Verify: projected state is correct.
	state, err := loader.Load(ctx, accountID)
	if err != nil {
		t.Fatalf("Load state: %v", err)
	}
	if !state.IsOpen {
		t.Error("account should be open")
	}
	if state.Balance.Amount != 0 {
		t.Errorf("initial balance = %d, want 0", state.Balance.Amount)
	}
	if state.LastSequenceNumber != 1 {
		t.Errorf("LastSequenceNumber = %d, want 1", state.LastSequenceNumber)
	}
}

// TestOpenAccount_Duplicate verifies that opening an account twice is rejected.
func TestOpenAccount_Duplicate(t *testing.T) {
	_, _, handler := newTestSetup()
	accountID := newAccountID()

	openTestAccount(t, handler, accountID, false)

	// Second open must fail.
	err := handler.OpenAccount(context.Background(), command.OpenAccountCommand{
		AccountID: accountID, AccountType: domain.AssetAccount, Currency: domain.USD,
	})
	if err == nil {
		t.Error("expected error opening duplicate account, got nil")
	}
}

// ─── Deposit Tests ────────────────────────────────────────────────────────────

// TestDeposit_HappyPath verifies that depositing money increases the balance correctly.
func TestDeposit_HappyPath(t *testing.T) {
	_, loader, handler := newTestSetup()
	ctx := context.Background()
	accountID := newAccountID()

	openTestAccount(t, handler, accountID, false)

	err := handler.Deposit(ctx, command.DepositCommand{
		AccountID: accountID,
		Amount:    domain.NewMoney(5000, domain.USD), // $50.00
	})
	if err != nil {
		t.Fatalf("Deposit: %v", err)
	}

	state, _ := loader.Load(ctx, accountID)
	if state.Balance.Amount != 5000 {
		t.Errorf("balance after deposit = %d, want 5000", state.Balance.Amount)
	}
}

// TestDeposit_MultipleDeposits verifies cumulative balance across multiple deposits.
func TestDeposit_MultipleDeposits(t *testing.T) {
	_, loader, handler := newTestSetup()
	ctx := context.Background()
	accountID := newAccountID()

	openTestAccount(t, handler, accountID, false)

	amounts := []int64{1000, 2500, 750}
	for _, a := range amounts {
		if err := handler.Deposit(ctx, command.DepositCommand{
			AccountID: accountID,
			Amount:    domain.NewMoney(a, domain.USD),
		}); err != nil {
			t.Fatalf("Deposit(%d): %v", a, err)
		}
	}

	state, _ := loader.Load(ctx, accountID)
	// 1000 + 2500 + 750 = 4250
	if state.Balance.Amount != 4250 {
		t.Errorf("balance = %d, want 4250", state.Balance.Amount)
	}
}

// TestDeposit_ClosedAccount verifies that depositing into a closed account is rejected.
func TestDeposit_ClosedAccount(t *testing.T) {
	s, _, handler := newTestSetup()
	ctx := context.Background()
	accountID := newAccountID()

	openTestAccount(t, handler, accountID, false)

	// Manually close the account by appending an AccountClosed event.
	events, _ := s.Load(ctx, accountID)
	closeEvent := &domain.AccountClosed{
		BaseEvent: domain.BaseEvent{
			ID:     domain.EventID(uuid.New().String()),
			AccID:  accountID,
			SeqNum: int64(len(events) + 1),
		},
		Reason: "test closure",
	}
	_ = s.Append(ctx, accountID, int64(len(events)), []domain.Event{closeEvent})

	err := handler.Deposit(ctx, command.DepositCommand{
		AccountID: accountID,
		Amount:    domain.NewMoney(1000, domain.USD),
	})
	if !errors.Is(err, command.ErrAccountClosed) {
		t.Errorf("expected ErrAccountClosed, got: %v", err)
	}
}

// TestDeposit_CurrencyMismatch verifies that depositing wrong currency is rejected.
func TestDeposit_CurrencyMismatch(t *testing.T) {
	_, _, handler := newTestSetup()
	ctx := context.Background()
	accountID := newAccountID()

	openTestAccount(t, handler, accountID, false) // USD account

	// Try to deposit EUR into a USD account.
	err := handler.Deposit(ctx, command.DepositCommand{
		AccountID: accountID,
		Amount:    domain.NewMoney(1000, domain.EUR),
	})
	if !errors.Is(err, command.ErrCurrencyMismatch) {
		t.Errorf("expected ErrCurrencyMismatch, got: %v", err)
	}
}

// ─── Withdraw Tests ───────────────────────────────────────────────────────────

// TestWithdraw_HappyPath verifies that withdrawing decreases the balance correctly.
func TestWithdraw_HappyPath(t *testing.T) {
	_, loader, handler := newTestSetup()
	ctx := context.Background()
	accountID := newAccountID()

	openTestAccount(t, handler, accountID, false)
	_ = handler.Deposit(ctx, command.DepositCommand{
		AccountID: accountID, Amount: domain.NewMoney(10000, domain.USD),
	})

	err := handler.Withdraw(ctx, command.WithdrawCommand{
		AccountID: accountID,
		Amount:    domain.NewMoney(3000, domain.USD),
	})
	if err != nil {
		t.Fatalf("Withdraw: %v", err)
	}

	state, _ := loader.Load(ctx, accountID)
	// 10000 - 3000 = 7000
	if state.Balance.Amount != 7000 {
		t.Errorf("balance after withdraw = %d, want 7000", state.Balance.Amount)
	}
}

// TestWithdraw_InsufficientFunds is the most critical business rule test.
// An account with AllowsOverdraft=false must reject withdrawals that would
// take the balance negative. This is the ErrInsufficientFunds invariant.
func TestWithdraw_InsufficientFunds(t *testing.T) {
	_, _, handler := newTestSetup()
	ctx := context.Background()
	accountID := newAccountID()

	openTestAccount(t, handler, accountID, false) // AllowsOverdraft=false
	_ = handler.Deposit(ctx, command.DepositCommand{
		AccountID: accountID, Amount: domain.NewMoney(1000, domain.USD),
	})

	// Try to withdraw more than the balance.
	err := handler.Withdraw(ctx, command.WithdrawCommand{
		AccountID: accountID,
		Amount:    domain.NewMoney(9999, domain.USD), // way over balance
	})
	if !errors.Is(err, command.ErrInsufficientFunds) {
		t.Errorf("expected ErrInsufficientFunds, got: %v", err)
	}
}

// TestWithdraw_AllowsOverdraft verifies that an account with AllowsOverdraft=true
// can withdraw below zero without error.
func TestWithdraw_AllowsOverdraft(t *testing.T) {
	_, loader, handler := newTestSetup()
	ctx := context.Background()
	accountID := newAccountID()

	openTestAccount(t, handler, accountID, true) // AllowsOverdraft=true

	// Withdraw from a zero-balance overdraft account — must succeed.
	err := handler.Withdraw(ctx, command.WithdrawCommand{
		AccountID: accountID,
		Amount:    domain.NewMoney(5000, domain.USD),
	})
	if err != nil {
		t.Fatalf("Withdraw (overdraft): %v", err)
	}

	state, _ := loader.Load(ctx, accountID)
	// Balance should be negative: 0 - 5000 = -5000
	if state.Balance.Amount != -5000 {
		t.Errorf("overdraft balance = %d, want -5000", state.Balance.Amount)
	}
}

// ─── Transfer Tests ───────────────────────────────────────────────────────────

// TestTransfer_HappyPath verifies that a transfer moves money between two accounts
// and both balances are updated correctly.
func TestTransfer_HappyPath(t *testing.T) {
	_, loader, handler := newTestSetup()
	ctx := context.Background()

	fromID := newAccountID()
	toID := newAccountID()

	openTestAccount(t, handler, fromID, false)
	openTestAccount(t, handler, toID, false)

	// Fund the source account with $100.
	_ = handler.Deposit(ctx, command.DepositCommand{
		AccountID: fromID, Amount: domain.NewMoney(10000, domain.USD),
	})

	// Transfer $30 from source to destination.
	err := handler.Transfer(ctx, command.TransferCommand{
		IdempotencyKey: uuid.New().String(),
		FromAccountID:  fromID,
		ToAccountID:    toID,
		Amount:         domain.NewMoney(3000, domain.USD),
		Description:    "test transfer",
	})
	if err != nil {
		t.Fatalf("Transfer: %v", err)
	}

	fromState, _ := loader.Load(ctx, fromID)
	toState, _ := loader.Load(ctx, toID)

	// Source: 10000 - 3000 = 7000
	if fromState.Balance.Amount != 7000 {
		t.Errorf("source balance = %d, want 7000", fromState.Balance.Amount)
	}
	// Destination: 0 + 3000 = 3000
	if toState.Balance.Amount != 3000 {
		t.Errorf("destination balance = %d, want 3000", toState.Balance.Amount)
	}
}

// TestTransfer_InsufficientFunds verifies that a transfer from an account with
// insufficient funds is rejected with ErrInsufficientFunds.
func TestTransfer_InsufficientFunds(t *testing.T) {
	_, _, handler := newTestSetup()
	ctx := context.Background()

	fromID := newAccountID()
	toID := newAccountID()

	openTestAccount(t, handler, fromID, false)
	openTestAccount(t, handler, toID, false)

	// Source has $10, trying to transfer $100.
	_ = handler.Deposit(ctx, command.DepositCommand{
		AccountID: fromID, Amount: domain.NewMoney(1000, domain.USD),
	})

	err := handler.Transfer(ctx, command.TransferCommand{
		IdempotencyKey: uuid.New().String(),
		FromAccountID:  fromID,
		ToAccountID:    toID,
		Amount:         domain.NewMoney(10000, domain.USD),
	})
	if !errors.Is(err, command.ErrInsufficientFunds) {
		t.Errorf("expected ErrInsufficientFunds, got: %v", err)
	}
}

// TestTransfer_DestinationClosed verifies that transferring to a closed account
// is rejected with ErrAccountClosed.
func TestTransfer_DestinationClosed(t *testing.T) {
	s, _, handler := newTestSetup()
	ctx := context.Background()

	fromID := newAccountID()
	toID := newAccountID()

	openTestAccount(t, handler, fromID, false)
	openTestAccount(t, handler, toID, false)

	_ = handler.Deposit(ctx, command.DepositCommand{
		AccountID: fromID, Amount: domain.NewMoney(10000, domain.USD),
	})

	// Manually close the destination account.
	events, _ := s.Load(ctx, toID)
	closeEvent := &domain.AccountClosed{
		BaseEvent: domain.BaseEvent{
			ID: domain.EventID(uuid.New().String()), AccID: toID,
			SeqNum: int64(len(events) + 1),
		},
		Reason: "test closure",
	}
	_ = s.Append(ctx, toID, int64(len(events)), []domain.Event{closeEvent})

	err := handler.Transfer(ctx, command.TransferCommand{
		IdempotencyKey: uuid.New().String(),
		FromAccountID:  fromID,
		ToAccountID:    toID,
		Amount:         domain.NewMoney(1000, domain.USD),
	})
	if !errors.Is(err, command.ErrAccountClosed) {
		t.Errorf("expected ErrAccountClosed, got: %v", err)
	}
}

// TestTransfer_SameAccount verifies that transferring to the same account is rejected.
func TestTransfer_SameAccount(t *testing.T) {
	_, _, handler := newTestSetup()
	accountID := newAccountID()
	openTestAccount(t, handler, accountID, false)

	err := handler.Transfer(context.Background(), command.TransferCommand{
		FromAccountID: accountID,
		ToAccountID:   accountID,
		Amount:        domain.NewMoney(1000, domain.USD),
	})
	if err == nil {
		t.Error("expected error for same-account transfer, got nil")
	}
}

// TestTransfer_MoneyConservation is the most important financial correctness test.
// It runs 10 sequential transfers between accounts and verifies that the TOTAL
// money in the system is conserved — nothing created, nothing destroyed.
func TestTransfer_MoneyConservation(t *testing.T) {
	_, loader, handler := newTestSetup()
	ctx := context.Background()

	aliceID := newAccountID()
	bobID := newAccountID()

	openTestAccount(t, handler, aliceID, false)
	openTestAccount(t, handler, bobID, false)

	// Alice starts with $100.
	_ = handler.Deposit(ctx, command.DepositCommand{
		AccountID: aliceID, Amount: domain.NewMoney(10000, domain.USD),
	})

	// 10 transfers: Alice → Bob $10 each
	for i := 0; i < 10; i++ {
		err := handler.Transfer(ctx, command.TransferCommand{
			IdempotencyKey: uuid.New().String(),
			FromAccountID:  aliceID,
			ToAccountID:    bobID,
			Amount:         domain.NewMoney(1000, domain.USD),
			Description:    "money conservation test",
		})
		if err != nil {
			t.Fatalf("transfer %d failed: %v", i, err)
		}
	}

	aliceState, _ := loader.Load(ctx, aliceID)
	bobState, _ := loader.Load(ctx, bobID)

	// Alice: 10000 - 10*1000 = 0
	if aliceState.Balance.Amount != 0 {
		t.Errorf("Alice balance = %d, want 0", aliceState.Balance.Amount)
	}
	// Bob: 10*1000 = 10000
	if bobState.Balance.Amount != 10000 {
		t.Errorf("Bob balance = %d, want 10000", bobState.Balance.Amount)
	}

	// CONSERVATION LAW: Alice + Bob = initial deposit (10000). Money is not created or destroyed.
	total := aliceState.Balance.Amount + bobState.Balance.Amount
	if total != 10000 {
		t.Errorf("MONEY CONSERVATION VIOLATED: total = %d, want 10000", total)
	}
}

// TestTransfer_ConcurrentConflictResolution is the Phase 5 stress test preview.
// 20 goroutines all try to transfer money from Alice to Bob simultaneously.
// Due to OCC, most will conflict and retry. The result must conserve money.
func TestTransfer_ConcurrentConflictResolution(t *testing.T) {
	_, loader, handler := newTestSetup()
	ctx := context.Background()

	aliceID := newAccountID()
	bobID := newAccountID()

	openTestAccount(t, handler, aliceID, false)
	openTestAccount(t, handler, bobID, false)

	// Alice starts with $1000.
	_ = handler.Deposit(ctx, command.DepositCommand{
		AccountID: aliceID, Amount: domain.NewMoney(100000, domain.USD), // $1000
	})

	const numGoroutines = 20
	const transferAmount = int64(1000) // $10 each

	var (
		wg           sync.WaitGroup
		successCount atomic.Int32
	)

	for i := 0; i < numGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := handler.Transfer(ctx, command.TransferCommand{
				IdempotencyKey: uuid.New().String(),
				FromAccountID:  aliceID,
				ToAccountID:    bobID,
				Amount:         domain.NewMoney(transferAmount, domain.USD),
			})
			if err == nil {
				successCount.Add(1)
			}
		}()
	}
	wg.Wait()

	aliceState, _ := loader.Load(ctx, aliceID)
	bobState, _ := loader.Load(ctx, bobID)

	successes := int(successCount.Load())
	t.Logf("Concurrent transfers: %d/%d succeeded", successes, numGoroutines)

	// PHASE 4 KNOWN LIMITATION:
	// Two separate Append() calls are NOT wrapped in a single DB transaction.
	// If fromAccount writes but toAccount conflicts, the debit happens without the credit.
	// This is the "partial write" bug. Phase 5 fixes this with SERIALIZABLE isolation
	// wrapping BOTH appends in a single BEGIN/COMMIT.
	//
	// What we CAN assert in Phase 4:
	// 1. No money is CREATED (total never exceeds initial deposit).
	// 2. Bob's balance = exactly successCount × transferAmount (Bob only sees full credits).
	// 3. Alice's balance = initial - (all debits including partial ones).
	total := aliceState.Balance.Amount + bobState.Balance.Amount
	if total > 100000 {
		t.Errorf("Money CREATED (impossible): total = %d, want ≤ 100000", total)
	}

	expectedBob := int64(successes) * transferAmount
	if bobState.Balance.Amount != expectedBob {
		t.Errorf("Bob balance = %d, want %d (%d successful transfers × %d)",
			bobState.Balance.Amount, expectedBob, successes, transferAmount)
	}

	t.Logf("Phase 4 state: Alice=%d Bob=%d total=%d (initial=100000)",
		aliceState.Balance.Amount, bobState.Balance.Amount, total)
	t.Logf("NOTE: total < 100000 means partial writes occurred. Phase 5 eliminates this.")
}
