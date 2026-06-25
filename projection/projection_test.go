package projection_test

import (
	"context"
	"errors"
	"fmt"
	"ledger/domain"
	"ledger/projection"
	"ledger/store"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

// ─── Test Helpers ─────────────────────────────────────────────────────────────

func newID() string { return uuid.New().String() }

// buildStream is a helper that creates a realistic event stream for an account:
// AccountOpened + N deposit TransactionCommitted events.
func buildStream(accountID domain.AccountID, accountType domain.AccountType, deposits []int64) []domain.Event {
	now := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	events := []domain.Event{}

	// Event 1: AccountOpened
	events = append(events, &domain.AccountOpened{
		BaseEvent: domain.BaseEvent{
			ID: domain.EventID(newID()), AccID: accountID,
			Timestamp: now, SeqNum: 1,
		},
		AccountType: accountType, Currency: domain.USD, AllowsOverdraft: false,
	})

	// Events 2..N: TransactionCommitted deposits
	for i, amount := range deposits {
		seq := int64(i + 2)
		ts := now.Add(time.Duration(i+1) * time.Hour)

		// Standard accounting for a deposit into an Asset account:
		// Debit the Asset account (asset balance goes UP on Debit — normal balance rule).
		// Credit the liability/income source (external money coming in).
		events = append(events, &domain.TransactionCommitted{
			BaseEvent: domain.BaseEvent{
				ID: domain.EventID(newID()), AccID: accountID,
				Timestamp: ts, SeqNum: seq,
			},
			TransactionID: domain.TransactionID(newID()),
			Entries: []domain.Entry{
				{AccountID: accountID, EntryType: domain.Debit, Amount: domain.NewMoney(amount, domain.USD)},   // Asset goes UP
				{AccountID: "external", EntryType: domain.Credit, Amount: domain.NewMoney(amount, domain.USD)}, // contra entry
			},
		})
	}
	return events
}

// buildWithdrawal creates a TransactionCommitted event that reduces an Asset account's balance.
// For an Asset account: Credit reduces the balance (normal balance is Debit, so Credit is a decrease).
func buildWithdrawal(accountID domain.AccountID, seq int64, amount int64, at time.Time) domain.Event {
	return &domain.TransactionCommitted{
		BaseEvent: domain.BaseEvent{
			ID: domain.EventID(newID()), AccID: accountID,
			Timestamp: at, SeqNum: seq,
		},
		TransactionID: domain.TransactionID(newID()),
		Entries: []domain.Entry{
			{AccountID: "merchant", EntryType: domain.Debit, Amount: domain.NewMoney(amount, domain.USD)}, // merchant's asset goes up
			{AccountID: accountID, EntryType: domain.Credit, Amount: domain.NewMoney(amount, domain.USD)}, // Asset goes DOWN (Credit reduces asset)
		},
	}
}

// ─── Project() Tests ──────────────────────────────────────────────────────────

// TestProject_EmptyStream verifies that projecting an empty stream
// returns a zero-value state with no error. (plan requirement: "must not error")
func TestProject_EmptyStream(t *testing.T) {
	state, err := projection.Project([]domain.Event{})
	if err != nil {
		t.Fatalf("Project(empty) returned error: %v", err)
	}
	if state.Balance.Amount != 0 {
		t.Errorf("expected zero balance, got %s", state.Balance)
	}
	if state.IsOpen {
		t.Error("empty stream should not produce an open account")
	}
}

// TestProject_AssetAccount_DepositAndWithdraw verifies correct balance math
// for an Asset account where credits increase and debits decrease the balance.
func TestProject_AssetAccount_DepositAndWithdraw(t *testing.T) {
	accountID := domain.AccountID("asset-acct-001")

	// Build: Open + deposit 10000 cents ($100) + deposit 5000 cents ($50)
	events := buildStream(accountID, domain.AssetAccount, []int64{10000, 5000})

	// Add a withdrawal of 3000 cents ($30)
	ts := time.Date(2025, 1, 1, 3, 0, 0, 0, time.UTC)
	events = append(events, buildWithdrawal(accountID, 4, 3000, ts))

	state, err := projection.Project(events)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// Expected: 10000 + 5000 - 3000 = 12000 cents ($120)
	if state.Balance.Amount != 12000 {
		t.Errorf("balance = %d, want 12000", state.Balance.Amount)
	}
	if !state.IsOpen {
		t.Error("account should be open")
	}
	if state.LastSequenceNumber != 4 {
		t.Errorf("LastSequenceNumber = %d, want 4", state.LastSequenceNumber)
	}
}

// TestProject_PointInTime verifies that projecting up to a past timestamp
// returns the balance at that historical moment — the core PIT query mechanic.
func TestProject_PointInTime(t *testing.T) {
	accountID := domain.AccountID("asset-pit-001")
	base := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)

	// Build stream: Open (base), deposit 5000 (base+1h), deposit 3000 (base+2h)
	events := []domain.Event{
		&domain.AccountOpened{
			BaseEvent:   domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base, SeqNum: 1},
			AccountType: domain.AssetAccount, Currency: domain.USD,
		},
		&domain.TransactionCommitted{
			BaseEvent:     domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base.Add(1 * time.Hour), SeqNum: 2},
			TransactionID: domain.TransactionID(newID()),
			Entries: []domain.Entry{
				{AccountID: accountID, EntryType: domain.Debit, Amount: domain.NewMoney(5000, domain.USD)},   // Asset UP
				{AccountID: "external", EntryType: domain.Credit, Amount: domain.NewMoney(5000, domain.USD)}, // contra
			},
		},
		&domain.TransactionCommitted{
			BaseEvent:     domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base.Add(2 * time.Hour), SeqNum: 3},
			TransactionID: domain.TransactionID(newID()),
			Entries: []domain.Entry{
				{AccountID: accountID, EntryType: domain.Debit, Amount: domain.NewMoney(3000, domain.USD)},   // Asset UP
				{AccountID: "external", EntryType: domain.Credit, Amount: domain.NewMoney(3000, domain.USD)}, // contra
			},
		},
	}

	// Simulate LoadUpTo(base + 90 minutes) — only first deposit exists at that point.
	pitEvents := []domain.Event{}
	cutoff := base.Add(90 * time.Minute)
	for _, e := range events {
		if !e.GetOccurredAt().After(cutoff) {
			pitEvents = append(pitEvents, e)
		}
	}

	state, err := projection.Project(pitEvents)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// At base+90min: only the 5000 deposit has happened. Second deposit (base+2h) is excluded.
	if state.Balance.Amount != 5000 {
		t.Errorf("point-in-time balance = %d, want 5000", state.Balance.Amount)
	}

	// Current balance (all events) should be 8000.
	currentState, _ := projection.Project(events)
	if currentState.Balance.Amount != 8000 {
		t.Errorf("current balance = %d, want 8000", currentState.Balance.Amount)
	}
}

// TestProject_AccountClosed verifies that a closed account is correctly reflected.
func TestProject_AccountClosed(t *testing.T) {
	accountID := domain.AccountID("closed-acct-001")
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	events := []domain.Event{
		&domain.AccountOpened{
			BaseEvent:   domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base, SeqNum: 1},
			AccountType: domain.AssetAccount, Currency: domain.USD,
		},
		&domain.AccountClosed{
			BaseEvent: domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base.Add(time.Hour), SeqNum: 2},
			Reason:    "customer request",
		},
	}

	state, err := projection.Project(events)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if state.IsOpen {
		t.Error("account should be closed after AccountClosed event")
	}
	if state.LastSequenceNumber != 2 {
		t.Errorf("LastSequenceNumber = %d, want 2", state.LastSequenceNumber)
	}
}

// unknownEventType satisfies the domain.Event interface but is not handled by the projector.
type unknownEventType struct {
	domain.BaseEvent
}

func (u *unknownEventType) GetEventType() string { return "SomeFutureEventTypeNotInRegistry" }

// TestProject_UnknownEventTypeDoesNotPanic verifies that an unknown event type
// is silently skipped, not panicked on. (plan requirement)
func TestProject_UnknownEventTypeDoesNotPanic(t *testing.T) {
	accountID := domain.AccountID("unknown-evt-acct")
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	events := []domain.Event{
		&domain.AccountOpened{
			BaseEvent:   domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base, SeqNum: 1},
			AccountType: domain.AssetAccount, Currency: domain.USD,
		},
		&unknownEventType{
			BaseEvent: domain.BaseEvent{
				ID: domain.EventID(newID()), AccID: accountID,
				Timestamp: base.Add(time.Minute), SeqNum: 2,
			},
		},
	}

	// Must not panic. Unknown event should be skipped.
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("Project panicked on unknown event type: %v", r)
		}
	}()

	state, err := projection.Project(events)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	// Balance should still be 0 (no deposits), and the account should be open.
	if state.Balance.Amount != 0 {
		t.Errorf("balance = %d, want 0", state.Balance.Amount)
	}
}

// TestProject_LiabilityAccount verifies that the Normal Balance rule is
// correctly applied: for Liability accounts, Credits increase balance.
func TestProject_LiabilityAccount(t *testing.T) {
	accountID := domain.AccountID("liability-acct-001")
	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	events := []domain.Event{
		&domain.AccountOpened{
			BaseEvent:   domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base, SeqNum: 1},
			AccountType: domain.LiabilityAccount, Currency: domain.USD,
		},
		// A LIABILITY account: money borrowed (Credit to liability = balance goes UP)
		&domain.TransactionCommitted{
			BaseEvent:     domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base.Add(time.Hour), SeqNum: 2},
			TransactionID: domain.TransactionID(newID()),
			Entries: []domain.Entry{
				{AccountID: "bank-asset", EntryType: domain.Debit, Amount: domain.NewMoney(50000, domain.USD)}, // bank's asset goes up
				{AccountID: accountID, EntryType: domain.Credit, Amount: domain.NewMoney(50000, domain.USD)},   // liability goes up
			},
		},
		// Repayment: Debit on liability account decreases balance
		&domain.TransactionCommitted{
			BaseEvent:     domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base.Add(2 * time.Hour), SeqNum: 3},
			TransactionID: domain.TransactionID(newID()),
			Entries: []domain.Entry{
				{AccountID: accountID, EntryType: domain.Debit, Amount: domain.NewMoney(10000, domain.USD)}, // repayment, liability goes down
				{AccountID: "bank-asset", EntryType: domain.Credit, Amount: domain.NewMoney(10000, domain.USD)},
			},
		},
	}

	state, err := projection.Project(events)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// 50000 borrowed - 10000 repaid = 40000 outstanding liability
	if state.Balance.Amount != 40000 {
		t.Errorf("liability balance = %d, want 40000", state.Balance.Amount)
	}
}

// ─── Loader (Cache + Store) Tests ─────────────────────────────────────────────

// TestLoader_CacheHit verifies that after the first Load, subsequent calls
// are served from cache without hitting the event store.
func TestLoader_CacheHit(t *testing.T) {
	ctx := context.Background()
	accountID := domain.AccountID(uuid.New().String())

	s := store.NewMemoryEventStore()
	redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	cache := projection.NewRedisProjectionCache(redisClient)
	loader := projection.NewLoader(s, cache)

	// Seed the event store.
	events := buildStream(accountID, domain.AssetAccount, []int64{10000})
	if err := s.Append(ctx, accountID, 0, events); err != nil {
		t.Fatalf("seed: %v", err)
	}

	// First Load: goes to the store (cache miss).
	state1, err := loader.Load(ctx, accountID)
	if err != nil {
		t.Fatalf("first Load: %v", err)
	}
	if state1.Balance.Amount != 10000 {
		t.Errorf("first load balance = %d, want 10000", state1.Balance.Amount)
	}

	// Verify the cache is now populated.
	cached, ok := cache.Get(accountID)
	if !ok {
		t.Fatal("expected cache to be populated after first Load")
	}
	if cached.Balance.Amount != 10000 {
		t.Errorf("cached balance = %d, want 10000", cached.Balance.Amount)
	}

	// Second Load: should come from cache (no event store needed).
	state2, err := loader.Load(ctx, accountID)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if state2.Balance.Amount != 10000 {
		t.Errorf("second load balance = %d, want 10000", state2.Balance.Amount)
	}
}

// TestLoader_InvalidateClearsCache verifies that Invalidate() forces the next
// Load to re-project from the event store — picking up new events.
func TestLoader_InvalidateClearsCache(t *testing.T) {
	ctx := context.Background()
	accountID := domain.AccountID(uuid.New().String())


	s := store.NewMemoryEventStore()
	redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	cache := projection.NewRedisProjectionCache(redisClient)
	loader := projection.NewLoader(s, cache)

	// Seed and load (populates cache with balance=10000).
	events := buildStream(accountID, domain.AssetAccount, []int64{10000})
	_ = s.Append(ctx, accountID, 0, events)
	state1, _ := loader.Load(ctx, accountID)
	if state1.Balance.Amount != 10000 {
		t.Fatalf("pre-invalidate balance = %d, want 10000", state1.Balance.Amount)
	}

	// Append a new deposit directly to the store (simulating what a command handler does).
	// Fix the sequence number: buildStream created 2 events (seq 1 and 2), so next is 3.
	newEvent3 := &domain.TransactionCommitted{
		BaseEvent: domain.BaseEvent{
			ID: domain.EventID(newID()), AccID: accountID,
			Timestamp: time.Now(), SeqNum: 3,
		},
		TransactionID: domain.TransactionID(newID()),
		Entries: []domain.Entry{
			{AccountID: accountID, EntryType: domain.Debit, Amount: domain.NewMoney(5000, domain.USD)},   // Asset UP
			{AccountID: "external", EntryType: domain.Credit, Amount: domain.NewMoney(5000, domain.USD)}, // contra
		},
	}
	_ = s.Append(ctx, accountID, 2, []domain.Event{newEvent3})

	// WITHOUT invalidation, cache still returns stale 10000.
	staleState, _ := loader.Load(ctx, accountID)
	if staleState.Balance.Amount != 10000 {
		t.Errorf("stale cache should return 10000, got %d", staleState.Balance.Amount)
	}

	// Now invalidate. Next Load must re-project from store.
	loader.Invalidate(accountID)

	freshState, err := loader.Load(ctx, accountID)
	if err != nil {
		t.Fatalf("Load after invalidate: %v", err)
	}
	// 10000 (deposit 1) + 5000 (deposit 2) = 15000
	if freshState.Balance.Amount != 15000 {
		t.Errorf("fresh balance after invalidate = %d, want 15000", freshState.Balance.Amount)
	}
}

// TestLoader_LoadAsOf_PointInTime verifies that LoadAsOf correctly returns the
// historical balance at a given point in time.
func TestLoader_LoadAsOf_PointInTime(t *testing.T) {
	ctx := context.Background()
	accountID := domain.AccountID(uuid.New().String())

	s := store.NewMemoryEventStore()
	redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	cache := projection.NewRedisProjectionCache(redisClient)
	loader := projection.NewLoader(s, cache)

	base := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)

	events := []domain.Event{
		&domain.AccountOpened{
			BaseEvent:   domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base, SeqNum: 1},
			AccountType: domain.AssetAccount, Currency: domain.USD,
		},
		&domain.TransactionCommitted{
			BaseEvent:     domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base.Add(1 * time.Hour), SeqNum: 2},
			TransactionID: domain.TransactionID(newID()),
			Entries: []domain.Entry{
				{AccountID: accountID, EntryType: domain.Debit, Amount: domain.NewMoney(8000, domain.USD)}, // Asset UP
				{AccountID: "ext", EntryType: domain.Credit, Amount: domain.NewMoney(8000, domain.USD)},    // contra
			},
		},
		&domain.TransactionCommitted{
			BaseEvent:     domain.BaseEvent{ID: domain.EventID(newID()), AccID: accountID, Timestamp: base.Add(3 * time.Hour), SeqNum: 3},
			TransactionID: domain.TransactionID(newID()),
			Entries: []domain.Entry{
				{AccountID: accountID, EntryType: domain.Debit, Amount: domain.NewMoney(2000, domain.USD)}, // Asset UP
				{AccountID: "ext", EntryType: domain.Credit, Amount: domain.NewMoney(2000, domain.USD)},    // contra
			},
		},
	}
	_ = s.Append(ctx, accountID, 0, events)

	// Point-in-time at base+2h: only first deposit (8000) has happened.
	pitState, err := loader.LoadAsOf(ctx, accountID, base.Add(2*time.Hour))
	if err != nil {
		t.Fatalf("LoadAsOf: %v", err)
	}
	if pitState.Balance.Amount != 8000 {
		t.Errorf("PIT balance = %d, want 8000", pitState.Balance.Amount)
	}

	// Current balance: both deposits = 10000.
	currentState, _ := loader.Load(ctx, accountID)
	if currentState.Balance.Amount != 10000 {
		t.Errorf("current balance = %d, want 10000", currentState.Balance.Amount)
	}

	// PIT result must differ from current (confirming they are different queries).
	if pitState.Balance.Amount == currentState.Balance.Amount {
		t.Error("PIT balance should differ from current balance")
	}
}

// TestProject_LastSequenceNumber verifies the LastSequenceNumber is always
// set to the sequence number of the final event. This is critical for OCC.
func TestProject_LastSequenceNumber(t *testing.T) {
	accountID := domain.AccountID("seq-acct")
	events := buildStream(accountID, domain.AssetAccount, []int64{1000, 2000, 3000})
	// stream has 4 events: AccountOpened(1) + 3 deposits (2,3,4)

	state, err := projection.Project(events)
	if err != nil {
		t.Fatalf("Project error: %v", err)
	}
	if state.LastSequenceNumber != 4 {
		t.Errorf("LastSequenceNumber = %d, want 4", state.LastSequenceNumber)
	}
}

// TestProject_ErrAccountNotOpen verifies that projection.ErrAccountNotOpen
// and projection.ErrAccountClosed are exported and usable by callers.
func TestProjection_ErrorsExported(t *testing.T) {
	// Just verify the error values are accessible and wrap correctly.
	if projection.ErrAccountNotOpen == nil {
		t.Error("ErrAccountNotOpen should not be nil")
	}
	if projection.ErrAccountClosed == nil {
		t.Error("ErrAccountClosed should not be nil")
	}
	wrapped := fmt.Errorf("test: %w", projection.ErrAccountClosed)
	if !errors.Is(wrapped, projection.ErrAccountClosed) {
		t.Error("ErrAccountClosed should unwrap correctly")
	}
}
