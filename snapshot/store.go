// Package snapshot-->an  optimization for the event-sourced ledger.
//
// WHY SNAPSHOTS EXIST:
// An account with 10,000 events requires replaying all 10,000 events on every cache miss to compute the current balance.
// That is O(N) reads per request.
//
// A snapshot is a persisted AccountState at a known sequence number.
// Instead of replaying from event 0, we:
//  1. Load the latest snapshot (fast: one row read).
//  2. Load only the events AFTER the snapshot sequence number.
//  3. Fold from the snapshot state — not from zero.
//
// CRITICAL DESIGN RULE:
// Snapshots are NEVER the source of truth. They are an optimization.
// If you delete every row in the snapshots table, the system still works correctly.
// It just becomes slower (falls back to replaying from event 0).
package snapshot

import (
	"context"
	"encoding/json"
	"ledger/domain"
	"ledger/projection"
	"sync"
	"time"
)

// Snapshot is a point-in-time checkpoint of an account's projected state,records the AccountState at a specific sequence_number.
type Snapshot struct {
	AccountID      domain.AccountID
	SequenceNumber int64                   // The last event that was folded into this snapshot.
	State          projection.AccountState // The full projected state at that sequence number.
	CreatedAt      time.Time
}

// SnapshotStore is the contract for reading and writing snapshots.
// Both in-memory(only used for unit testing) and Postgres(production) implementations satisfy this interface.
type SnapshotStore interface {
	Save(ctx context.Context, snap Snapshot) error // Save persists a snapshot. Overwrites any previous snapshot for this account.

	// Load returns the latest(last saved) snapshot for an account, if one exists.
	// Returns (zero, false, nil) if no snapshot exists — the caller must replay from event 0.
	Load(ctx context.Context, accountID domain.AccountID) (Snapshot, bool, error)
}

//In-Memory Implementation

// MemorySnapshotStore is a thread-safe in-memory SnapshotStore.Used in tests and when running without Postgres.
type MemorySnapshotStore struct {
	mu    sync.RWMutex
	snaps map[domain.AccountID]Snapshot
}

func NewMemorySnapshotStore() *MemorySnapshotStore {
	return &MemorySnapshotStore{snaps: make(map[domain.AccountID]Snapshot)}
}

func (m *MemorySnapshotStore) Save(_ context.Context, snap Snapshot) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	snap.CreatedAt = time.Now().UTC()
	m.snaps[snap.AccountID] = snap
	return nil
}

func (m *MemorySnapshotStore) Load(_ context.Context, accountID domain.AccountID) (Snapshot, bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.snaps[accountID]
	return s, ok, nil
}

//JSON Serialisation Helpers for Postgres, to store AccountState as JSONB.

// MarshalState serialises an AccountState to JSON for storage.
func MarshalState(state projection.AccountState) ([]byte, error) {
	return json.Marshal(state)
}

// UnmarshalState deserialises a JSON blob back into an AccountState.
func UnmarshalState(data []byte) (projection.AccountState, error) {
	var s projection.AccountState
	if err := json.Unmarshal(data, &s); err != nil {
		return projection.AccountState{}, err
	}
	return s, nil
}
