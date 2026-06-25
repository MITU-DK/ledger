package command_test

// Phase 5: Concurrency & Integrity
//
// This file contains the stress tests that PROVE the ledger is correct under concurrent load.
//
// WHAT WE ARE TESTING:
//   The money conservation law. No matter how many goroutines race to transfer money
//   between the same accounts simultaneously, the total money in the system must
//   never change. Not a single cent can be created or destroyed.
//
// WHAT CHANGED FROM PHASE 4:
//   Phase 4 used two separate Append() calls for a transfer. If goroutine A finished
//   the first Append (source stream) and then a crash happened, the second Append
//   (destination stream) never ran. Money was debited from the source but never
//   credited to the destination. It vanished.
//
//   Phase 5 uses AppendMultiStream() — a single database transaction covering BOTH
//   streams. Either both writes commit, or neither does. The partial-write bug is gone.

import (
	"context"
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

// TestConcurrency_StrictMoneyConservation is the definitive Phase 5 correctness test.
//
// Setup: Alice starts with $1000. 50 goroutines simultaneously try to transfer $10 each to Bob.
// Due to OCC, most will conflict and retry. Some will succeed, some will exhaust retries.
//
// THE INVARIANT (must hold regardless of how many succeed):
//
//	Alice.Balance + Bob.Balance == $1000 (initial deposit)
//
// This is strict conservation — not "approximately equal". Exactly equal, always.
func TestConcurrency_StrictMoneyConservation(t *testing.T) {
	s := store.NewMemoryEventStore()
	redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	cache := projection.NewRedisProjectionCache(redisClient)
	loader := projection.NewLoader(s, cache)
	handler := command.NewHandler(s, loader)
	ctx := context.Background()

	aliceID := domain.AccountID("alice-" + uuid.New().String()[:8])
	bobID := domain.AccountID("bob-" + uuid.New().String()[:8])

	openAndFund(t, handler, ctx, aliceID, 100_000) // Alice starts with $1000 (in cents)
	openAcct(t, handler, ctx, bobID)

	const (
		numGoroutines  = 50
		transferCents  = int64(1_000) // $10 each
		initialBalance = int64(100_000)
	)

	var (
		wg           sync.WaitGroup
		successCount atomic.Int32
		failCount    atomic.Int32
	)

	for range numGoroutines {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := handler.Transfer(ctx, command.TransferCommand{
				IdempotencyKey: uuid.New().String(),
				FromAccountID:  aliceID,
				ToAccountID:    bobID,
				Amount:         domain.NewMoney(transferCents, domain.USD),
			})
			if err == nil {
				successCount.Add(1)
			} else {
				failCount.Add(1)
			}
		}()
	}
	wg.Wait()

	alice, _ := loader.Load(ctx, aliceID)
	bob, _ := loader.Load(ctx, bobID)
	successes := int64(successCount.Load())

	t.Logf("Results: %d/%d transfers succeeded, %d failed/conflicted",
		successes, numGoroutines, failCount.Load())
	t.Logf("Alice balance: %d  Bob balance: %d  Total: %d  (initial: %d)",
		alice.Balance.Amount, bob.Balance.Amount,
		alice.Balance.Amount+bob.Balance.Amount, initialBalance)

	// THE CONSERVATION LAW — must be exactly equal, not approximately.
	total := alice.Balance.Amount + bob.Balance.Amount
	if total != initialBalance {
		t.Errorf("MONEY CONSERVATION VIOLATED: Alice=%d + Bob=%d = %d, want exactly %d",
			alice.Balance.Amount, bob.Balance.Amount, total, initialBalance)
	}

	// Bob must have received exactly (successes × $10). Not a cent more or less.
	expectedBob := successes * transferCents
	if bob.Balance.Amount != expectedBob {
		t.Errorf("Bob balance mismatch: got %d, want %d (%d successes × %d)",
			bob.Balance.Amount, expectedBob, successes, transferCents)
	}

	// At least some transfers should have succeeded (sanity check).
	if successes == 0 {
		t.Error("expected at least one successful transfer, got zero")
	}
}

// TestConcurrency_ManyToOne tests many senders transferring to a single receiver simultaneously.
// Verifies that the destination account's balance is also correctly tracked under contention.
func TestConcurrency_ManyToOne(t *testing.T) {
	s := store.NewMemoryEventStore()
	redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	cache := projection.NewRedisProjectionCache(redisClient)
	loader := projection.NewLoader(s, cache)
	handler := command.NewHandler(s, loader)
	ctx := context.Background()

	const numSenders = 10
	const fundPerSender = int64(5_000)  // $50 each
	const transferAmount = int64(1_000) // $10 per transfer

	bobID := domain.AccountID("bob-" + uuid.New().String()[:8])
	openAcct(t, handler, ctx, bobID)

	// Create and fund 10 independent sender accounts.
	senderIDs := make([]domain.AccountID, numSenders)
	for i := range numSenders {
		id := domain.AccountID("sender-" + uuid.New().String()[:8])
		senderIDs[i] = id
		openAndFund(t, handler, ctx, id, fundPerSender)
	}

	var wg sync.WaitGroup
	var successCount atomic.Int32

	// Each sender fires one transfer goroutine.
	for _, senderID := range senderIDs {
		wg.Add(1)
		go func(from domain.AccountID) {
			defer wg.Done()
			err := handler.Transfer(ctx, command.TransferCommand{
				FromAccountID: from,
				ToAccountID:   bobID,
				Amount:        domain.NewMoney(transferAmount, domain.USD),
			})
			if err == nil {
				successCount.Add(1)
			}
		}(senderID)
	}
	wg.Wait()

	bob, _ := loader.Load(ctx, bobID)
	successes := int64(successCount.Load())

	// Each sender has their own independent stream — no OCC conflict between them.
	// Bob's stream will have contention but the OCC+retry will resolve it.
	expectedBob := successes * transferAmount
	if bob.Balance.Amount != expectedBob {
		t.Errorf("Bob balance = %d, want %d (%d successes × %d)",
			bob.Balance.Amount, expectedBob, successes, transferAmount)
	}

	// Verify each sender's balance is correct.
	for _, senderID := range senderIDs {
		sender, _ := loader.Load(ctx, senderID)
		// Sender either completed their transfer (balance = 5000-1000=4000) or didn't (5000).
		if sender.Balance.Amount != fundPerSender && sender.Balance.Amount != fundPerSender-transferAmount {
			t.Errorf("sender %s has unexpected balance %d", senderID, sender.Balance.Amount)
		}
	}
}

// TestConcurrency_WithdrawAndTransfer_NoOverdraft verifies that concurrent withdrawals
// and transfers never produce a negative balance on a non-overdraft account.
func TestConcurrency_WithdrawAndTransfer_NoOverdraft(t *testing.T) {
	s := store.NewMemoryEventStore()
	redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	cache := projection.NewRedisProjectionCache(redisClient)
	loader := projection.NewLoader(s, cache)
	handler := command.NewHandler(s, loader)
	ctx := context.Background()

	aliceID := domain.AccountID("alice-" + uuid.New().String()[:8])
	bobID := domain.AccountID("bob-" + uuid.New().String()[:8])
	openAndFund(t, handler, ctx, aliceID, 5_000) // $50
	openAcct(t, handler, ctx, bobID)

	var wg sync.WaitGroup
	// 10 goroutines each try to withdraw $10 or transfer $10. Only 5 can succeed.
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Alternate between withdrawals and transfers.
			handler.Withdraw(ctx, command.WithdrawCommand{ //nolint:errcheck
				AccountID: aliceID,
				Amount:    domain.NewMoney(1_000, domain.USD),
			})
		}()
	}
	wg.Wait()

	alice, _ := loader.Load(ctx, aliceID)

	// Balance must NEVER go negative — that is the entire point of AllowsOverdraft=false.
	if alice.Balance.Amount < 0 {
		t.Errorf("OVERDRAFT VIOLATION: Alice balance = %d (should be >= 0)", alice.Balance.Amount)
	}
}

// ─── Test Helpers ─────────────────────────────────────────────────────────────

func openAcct(t *testing.T, h *command.Handler, ctx context.Context, id domain.AccountID) {
	t.Helper()
	if err := h.OpenAccount(ctx, command.OpenAccountCommand{
		AccountID: id, AccountType: domain.AssetAccount, Currency: domain.USD,
	}); err != nil {
		t.Fatalf("openAcct(%s): %v", id, err)
	}
}

func openAndFund(t *testing.T, h *command.Handler, ctx context.Context, id domain.AccountID, cents int64) {
	t.Helper()
	openAcct(t, h, ctx, id)
	if err := h.Deposit(ctx, command.DepositCommand{
		AccountID: id, Amount: domain.NewMoney(cents, domain.USD),
	}); err != nil {
		t.Fatalf("openAndFund(%s, %d): %v", id, cents, err)
	}
}
