package store_test

import (
	"context"
	"errors"
	"ledger/domain"
	"ledger/store"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

//Helpers events type

// makeAccountOpened builds a valid AccountOpened event with the given sequence number.
func makeAccountOpened(accountID domain.AccountID, seq int64, at time.Time) domain.Event {
	return &domain.AccountOpened{
		BaseEvent: domain.BaseEvent{
			ID:        domain.EventID(uuid.New().String()),
			AccID:     accountID,
			Timestamp: at,
			SeqNum:    seq,
		},
		AccountType:     domain.AssetAccount,
		Currency:        domain.USD,
		AllowsOverdraft: false,
		OwnerName:       "Test User",
	}
}

// makeTransactionCommitted builds a valid TransactionCommitted event.
func makeTransactionCommitted(accountID domain.AccountID, seq int64, at time.Time, amount int64) domain.Event {
	return &domain.TransactionCommitted{
		BaseEvent: domain.BaseEvent{
			ID:        domain.EventID(uuid.New().String()),
			AccID:     accountID,
			Timestamp: at,
			SeqNum:    seq,
		},
		TransactionID: domain.TransactionID(uuid.New().String()),
		Entries: []domain.Entry{
			{AccountID: accountID, EntryType: domain.Credit, Amount: domain.NewMoney(amount, domain.USD)},
			{AccountID: "external-source", EntryType: domain.Debit, Amount: domain.NewMoney(amount, domain.USD)},
		},
		Description: "test deposit",
	}
}

// ─── Tests ────────────────────────────────────────────────────────────────────

// TestMemoryStore_AppendAndLoad tests the basic append + load roundtrip.
// After appending events, Load must return them in sequence order.
func TestMemoryStore_AppendAndLoad(t *testing.T) {
	s := store.NewMemoryEventStore()
	ctx := context.Background()
	accountID := domain.AccountID("account-roundtrip")
	now := time.Now()

	events := []domain.Event{
		makeAccountOpened(accountID, 1, now.Add(-2*time.Hour)),
		makeTransactionCommitted(accountID, 2, now.Add(-1*time.Hour), 5000),
		makeTransactionCommitted(accountID, 3, now, 3000),
	}

	// Append with expectedVersion=0 (new stream)
	if err := s.Append(ctx, accountID, 0, events); err != nil {
		t.Fatalf("Append failed: %v", err)
	}

	loaded, err := s.Load(ctx, accountID)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if len(loaded) != 3 {
		t.Errorf("expected 3 events, got %d", len(loaded))
	}

	// Verify sequence order
	for i, e := range loaded {
		expectedSeq := int64(i + 1)
		if e.GetSequenceNumber() != expectedSeq {
			t.Errorf("event %d: expected sequence %d, got %d", i, expectedSeq, e.GetSequenceNumber())
		}
	}
}

// TestMemoryStore_LoadUpTo tests the point-in-time query mechanism.
// Events after the asOf timestamp must be excluded.
func TestMemoryStore_LoadUpTo(t *testing.T) {
	s := store.NewMemoryEventStore()
	ctx := context.Background()
	accountID := domain.AccountID("account-pit")

	base := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	tuesday := base.Add(2 * 24 * time.Hour)  // Jan 3
	thursday := base.Add(4 * 24 * time.Hour) // Jan 5

	events := []domain.Event{
		makeAccountOpened(accountID, 1, base),                  // Jan 1
		makeTransactionCommitted(accountID, 2, tuesday, 10000), // Jan 3 — deposit
		makeTransactionCommitted(accountID, 3, thursday, 5000), // Jan 5 — deposit
	}

	if err := s.Append(ctx, accountID, 0, events); err != nil {
		t.Fatalf("Append: %v", err)
	}

	// Query: what events existed as of Jan 4 (Wednesday)?
	wednesday := base.Add(3 * 24 * time.Hour)
	loaded, err := s.LoadUpTo(ctx, accountID, wednesday)
	if err != nil {
		t.Fatalf("LoadUpTo: %v", err)
	}

	// Should see AccountOpened + first deposit (Jan 1 + Jan 3), but NOT Jan 5 deposit.
	if len(loaded) != 2 {
		t.Errorf("LoadUpTo(Wednesday): expected 2 events, got %d", len(loaded))
	}
}

// TestMemoryStore_EmptyLoad tests that loading a non-existent stream returns
// an empty slice, not an error. The projector handles empty slices gracefully.
func TestMemoryStore_EmptyLoad(t *testing.T) {
	s := store.NewMemoryEventStore()
	ctx := context.Background()

	events, err := s.Load(ctx, domain.AccountID("nonexistent"))
	if err != nil {
		t.Errorf("Load on nonexistent account should not error, got: %v", err)
	}
	if len(events) != 0 {
		t.Errorf("expected empty slice, got %d events", len(events))
	}
}

// TestMemoryStore_ConcurrencyConflict tests the OCC mechanism.
// Two goroutines both try to append to the same stream with the same expectedVersion.
// Only one must win; the other must receive ErrConcurrencyConflict.
func TestMemoryStore_ConcurrencyConflict(t *testing.T) {
	s := store.NewMemoryEventStore()
	ctx := context.Background()
	accountID := domain.AccountID("account-occ")
	now := time.Now()

	// Seed the stream with the AccountOpened event so both goroutines read version=1.
	seed := []domain.Event{makeAccountOpened(accountID, 1, now.Add(-time.Hour))}
	if err := s.Append(ctx, accountID, 0, seed); err != nil {
		t.Fatalf("seed Append: %v", err)
	}

	// Both goroutines believe the stream is at version 1.
	const numConcurrent = 50
	var (
		wg            sync.WaitGroup
		successCount  atomic.Int32
		conflictCount atomic.Int32
	)

	for i := 0; i < numConcurrent; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// They all say: "Expected version is 1. Here is event 2. all try to write seq=2
			err := s.Append(ctx, accountID, 1, []domain.Event{makeTransactionCommitted(accountID, 2, now, 100)}) // all claim expectedVersion=1
			if err == nil {
				successCount.Add(1)
			} else if errors.Is(err, store.ErrConcurrencyConflict) {
				conflictCount.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if successCount.Load() != 1 {
		t.Errorf("expected exactly 1 success, got %d", successCount.Load())
	}
	if conflictCount.Load() != numConcurrent-1 {
		t.Errorf("expected %d conflicts, got %d", numConcurrent-1, conflictCount.Load())
	}
}

// TestMemoryStore_AppendEmptyBatch verifies that appending zero events is rejected.
func TestMemoryStore_AppendEmptyBatch(t *testing.T) {
	s := store.NewMemoryEventStore()
	ctx := context.Background()
	err := s.Append(ctx, "account-x", 0, []domain.Event{})
	if !errors.Is(err, store.ErrEmptyEventBatch) {
		t.Errorf("expected ErrEmptyEventBatch, got: %v", err)
	}
}

// TestMemoryStore_MultipleAppends verifies sequential appends work correctly.
// Each subsequent Append must use the new expectedVersion (stream length after last write).
func TestMemoryStore_MultipleAppends(t *testing.T) {
	s := store.NewMemoryEventStore()
	ctx := context.Background()
	accountID := domain.AccountID("account-sequential")
	now := time.Now()

	// First append: seq 1
	err := s.Append(ctx, accountID, 0, []domain.Event{
		makeAccountOpened(accountID, 1, now.Add(-2*time.Hour)),
	})
	if err != nil {
		t.Fatalf("first append: %v", err)
	}

	// Second append: seq 2 — expectedVersion=1 (previous stream length)
	err = s.Append(ctx, accountID, 1, []domain.Event{
		makeTransactionCommitted(accountID, 2, now.Add(-time.Hour), 5000),
	})
	if err != nil {
		t.Fatalf("second append: %v", err)
	}

	// Third append: seq 3 — expectedVersion=2
	err = s.Append(ctx, accountID, 2, []domain.Event{
		makeTransactionCommitted(accountID, 3, now, 2500),
	})
	if err != nil {
		t.Fatalf("third append: %v", err)
	}

	loaded, _ := s.Load(ctx, accountID)
	if len(loaded) != 3 {
		t.Errorf("expected 3 events total, got %d", len(loaded))
	}
}
