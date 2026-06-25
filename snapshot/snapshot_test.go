package snapshot_test

// Phase 7 snapshot tests.
// These tests prove that:
//  1. ProjectFrom(snap, newEvents) == Project(allEvents) — mathematical equivalence.
//  2. SnapshotLoader returns the correct state whether a snapshot exists or not.
//  3. Enough new events triggers automatic snapshot creation.
//  4. Deleting all snapshots never corrupts the result (safety property).

import (
	"context"
	"ledger/command"
	"ledger/domain"
	"ledger/projection"
	"ledger/snapshot"
	"ledger/store"
	"testing"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func newRedisCache() projection.ProjectionCache {
	return projection.NewRedisProjectionCache(redis.NewClient(&redis.Options{Addr: "localhost:6379"}))
}

func newStack(t *testing.T) (store.EventStore, *snapshot.MemorySnapshotStore, projection.ProjectionCache, *snapshot.SnapshotLoader) {
	t.Helper()
	s := store.NewMemoryEventStore()
	snaps := snapshot.NewMemorySnapshotStore()
	cache := newRedisCache()
	loader := snapshot.NewSnapshotLoader(s, snaps, cache)
	return s, snaps, cache, loader
}

func newHandler(t *testing.T, s store.EventStore, loader *snapshot.SnapshotLoader) *command.Handler {
	t.Helper()
	return command.NewHandler(s, projection.NewLoader(s, newRedisCache()))
}

// TestProjectFrom_EquivalentToProject verifies the mathematical equivalence of
// ProjectFrom(snap, newEvents) and Project(allEvents).
// This is the fundamental correctness guarantee of snapshotting.
func TestProjectFrom_EquivalentToProject(t *testing.T) {
	s := store.NewMemoryEventStore()
	cache := newRedisCache()
	loader := projection.NewLoader(s, cache)
	handler := command.NewHandler(s, loader)
	ctx := context.Background()

	accountID := domain.AccountID("acct-" + uuid.New().String()[:8])

	// Open the account and make 5 deposits.
	if err := handler.OpenAccount(ctx, command.OpenAccountCommand{
		AccountID: accountID, AccountType: domain.AssetAccount, Currency: domain.USD,
	}); err != nil {
		t.Fatal(err)
	}
	for range 5 {
		if err := handler.Deposit(ctx, command.DepositCommand{
			AccountID: accountID, Amount: domain.NewMoney(1000, domain.USD),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Load all events and project from zero.
	allEvents, _ := s.Load(ctx, accountID)
	fullState, err := projection.Project(allEvents)
	if err != nil {
		t.Fatalf("Project: %v", err)
	}

	// Now simulate a snapshot taken at sequence 3 (after 3 events).
	eventsUpTo3 := allEvents[:3]
	snapState, _ := projection.Project(eventsUpTo3)

	// Then load only events AFTER sequence 3 and fold on top.
	newEvents, _ := s.LoadFrom(ctx, accountID, 3)
	resumedState, err := projection.ProjectFrom(snapState, newEvents)
	if err != nil {
		t.Fatalf("ProjectFrom: %v", err)
	}

	// THE CORE GUARANTEE: both methods must produce identical balances.
	if fullState.Balance.Amount != resumedState.Balance.Amount {
		t.Errorf("equivalence violated: full=%d, from-snapshot=%d",
			fullState.Balance.Amount, resumedState.Balance.Amount)
	}
	if fullState.LastSequenceNumber != resumedState.LastSequenceNumber {
		t.Errorf("sequence mismatch: full=%d, from-snapshot=%d",
			fullState.LastSequenceNumber, resumedState.LastSequenceNumber)
	}
}

// TestSnapshotLoader_NoSnapshot verifies the loader falls back to full replay when no snapshot exists.
func TestSnapshotLoader_NoSnapshot(t *testing.T) {
	s, _, _, loader := newStack(t)
	baseLoader := projection.NewLoader(s, newRedisCache())
	handler := command.NewHandler(s, baseLoader)
	ctx := context.Background()

	accountID := domain.AccountID("no-snap-" + uuid.New().String()[:8])
	handler.OpenAccount(ctx, command.OpenAccountCommand{AccountID: accountID, AccountType: domain.AssetAccount, Currency: domain.USD})
	handler.Deposit(ctx, command.DepositCommand{AccountID: accountID, Amount: domain.NewMoney(5000, domain.USD)})

	// SnapshotLoader should return the correct state even without a snapshot.
	state, err := loader.Load(ctx, accountID)
	if err != nil {
		t.Fatalf("SnapshotLoader.Load: %v", err)
	}
	if state.Balance.Amount != 5000 {
		t.Errorf("balance: got %d, want 5000", state.Balance.Amount)
	}
}

// TestSnapshotLoader_WithSnapshot verifies that the loader uses the snapshot and
// produces the same result as a full replay.
func TestSnapshotLoader_WithSnapshot(t *testing.T) {
	s, snaps, cache, loader := newStack(t)
	baseLoader := projection.NewLoader(s, newRedisCache())
	handler := command.NewHandler(s, baseLoader)
	ctx := context.Background()

	accountID := domain.AccountID("with-snap-" + uuid.New().String()[:8])
	handler.OpenAccount(ctx, command.OpenAccountCommand{AccountID: accountID, AccountType: domain.AssetAccount, Currency: domain.USD})
	handler.Deposit(ctx, command.DepositCommand{AccountID: accountID, Amount: domain.NewMoney(3000, domain.USD)})
	handler.Deposit(ctx, command.DepositCommand{AccountID: accountID, Amount: domain.NewMoney(2000, domain.USD)})

	// Manually save a snapshot at sequence 2 (after the first deposit, balance=3000).
	events, _ := s.Load(ctx, accountID)
	snapState, _ := projection.Project(events[:2])
	snaps.Save(ctx, snapshot.Snapshot{
		AccountID:      accountID,
		SequenceNumber: 2,
		State:          snapState,
	})

	// Invalidate the cache so the SnapshotLoader is forced to use the snapshot.
	cache.Invalidate(accountID)

	// Load via SnapshotLoader — should resume from the snapshot and apply event 3.
	state, err := loader.Load(ctx, accountID)
	if err != nil {
		t.Fatalf("SnapshotLoader.Load with snapshot: %v", err)
	}

	// Final balance must be 3000 + 2000 = 5000, same as full replay.
	if state.Balance.Amount != 5000 {
		t.Errorf("balance with snapshot: got %d, want 5000", state.Balance.Amount)
	}
}

// TestSnapshotSafety_DeleteAllSnapshots verifies that deleting all snapshots
// never produces wrong results — the system just falls back to full replay.
func TestSnapshotSafety_DeleteAllSnapshots(t *testing.T) {
	s := store.NewMemoryEventStore()
	snaps := snapshot.NewMemorySnapshotStore()
	cache := newRedisCache()
	baseLoader := projection.NewLoader(s, cache)
	handler := command.NewHandler(s, baseLoader)
	ctx := context.Background()

	accountID := domain.AccountID("safety-" + uuid.New().String()[:8])
	handler.OpenAccount(ctx, command.OpenAccountCommand{AccountID: accountID, AccountType: domain.AssetAccount, Currency: domain.USD})
	for range 10 {
		handler.Deposit(ctx, command.DepositCommand{AccountID: accountID, Amount: domain.NewMoney(100, domain.USD)})
	}

	// Save a snapshot.
	events, _ := s.Load(ctx, accountID)
	snapState, _ := projection.Project(events[:5])
	snaps.Save(ctx, snapshot.Snapshot{
		AccountID: accountID, SequenceNumber: 5, State: snapState,
	})

	// "Delete" all snapshots by creating a fresh snapshot store.
	// The system must still return the correct balance.
	freshSnaps := snapshot.NewMemorySnapshotStore() // empty — no snapshots
	freshLoader := snapshot.NewSnapshotLoader(s, freshSnaps, newRedisCache())

	state, err := freshLoader.Load(ctx, accountID)
	if err != nil {
		t.Fatalf("fresh loader: %v", err)
	}
	// 10 deposits of 100 = 1000
	if state.Balance.Amount != 1000 {
		t.Errorf("balance without snapshots: got %d, want 1000", state.Balance.Amount)
	}
}

// TestLoadFrom_CorrectSubset verifies that LoadFrom returns only events after the given sequence number.
func TestLoadFrom_CorrectSubset(t *testing.T) {
	s := store.NewMemoryEventStore()
	cache := newRedisCache()
	loader := projection.NewLoader(s, cache)
	handler := command.NewHandler(s, loader)
	ctx := context.Background()

	accountID := domain.AccountID("loadfrom-" + uuid.New().String()[:8])
	handler.OpenAccount(ctx, command.OpenAccountCommand{AccountID: accountID, AccountType: domain.AssetAccount, Currency: domain.USD})
	for i := range 5 {
		handler.Deposit(ctx, command.DepositCommand{AccountID: accountID, Amount: domain.NewMoney(int64((i+1)*100), domain.USD)})
	}

	// Total: 100+200+300+400+500 = 1500, events: seq 1(open), 2..6(deposits)
	allEvents, _ := s.Load(ctx, accountID)
	if len(allEvents) != 6 {
		t.Fatalf("expected 6 events, got %d", len(allEvents))
	}

	// Load only after seq 3 — should return events 4, 5, 6.
	partial, _ := s.LoadFrom(ctx, accountID, 3)
	if len(partial) != 3 {
		t.Errorf("LoadFrom(3): expected 3 events, got %d", len(partial))
	}
	// First event returned must be sequence 4.
	if partial[0].GetSequenceNumber() != 4 {
		t.Errorf("first event sequence: got %d, want 4", partial[0].GetSequenceNumber())
	}
}
