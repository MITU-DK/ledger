// Package store also provides an in-memory EventStore implementation.
// This is NOT for production use. It exists solely for unit and integration tests so that tests run instantly without needing a running Postgres database.
//
// The in-memory store faithfully implements the same OCC semantics as the Postgres store — concurrent appends to the same account stream will conflict correctly.
package store

import (
	"context"
	"fmt"
	"ledger/domain"
	"sync"
	"time"
)

// MemoryEventStore is a thread-safe, in-memory implementation of EventStore.
// It uses a map[AccountID][]Event as its backing store, protected by a RWMutex.
//
// Thread-safety:
//
//	Read operations (Load, LoadUpTo) hold a read lock.
//	Write operations (Append) hold a write lock for the OCC check + insert.
//	This ensures concurrent reads are fast, while concurrent writes are  serialized and checked for version conflicts.
type MemoryEventStore struct {
	mu      sync.RWMutex
	streams map[domain.AccountID][]domain.Event
}

// NewMemoryEventStore creates a new empty in-memory EventStore.
func NewMemoryEventStore() *MemoryEventStore {
	return &MemoryEventStore{
		streams: make(map[domain.AccountID][]domain.Event),
	}
}

// Append adds events to the account's in-memory stream.
// It enforces OCC: if the current stream length does not match expectedVersion,
// it returns ErrConcurrencyConflict, exactly mirroring the Postgres implementation.
func (m *MemoryEventStore) Append(ctx context.Context, accountID domain.AccountID, expectedVersion int64, events []domain.Event) error {
	if len(events) == 0 {
		return ErrEmptyEventBatch
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	existing := m.streams[accountID]
	currentVersion := int64(len(existing)) // sequence_number of the last event

	// OCC check: the caller must have read up to expectedVersion. If the stream has grown since then, reject with a conflict.
	if currentVersion != expectedVersion {
		return fmt.Errorf("%w: account=%s, expected version %d but current is %d",
			ErrConcurrencyConflict, accountID, expectedVersion, currentVersion)
	}

	// Also validate that the incoming events have correct sequence numbers.
	for i, e := range events {
		expectedSeq := expectedVersion + int64(i) + 1
		if e.GetSequenceNumber() != expectedSeq {
			return fmt.Errorf("event sequence mismatch: expected %d, got %d for event %s",
				expectedSeq, e.GetSequenceNumber(), e.GetEventID())
		}
	}

	m.streams[accountID] = append(existing, events...)
	return nil
}

// AppendMultiStream atomically writes events to TWO account streams.
// This eliminates the partial-write bug from Phase 4.
//
// HOW ATOMICITY IS ACHIEVED IN MEMORY:
//
//	One mutex lock covers BOTH streams for the entire operation.
//	If either OCC check fails, we return before writing to either stream.
//	There is no "half-committed" state possible.
func (m *MemoryEventStore) AppendMultiStream(
	ctx context.Context,
	fromAccountID domain.AccountID, fromExpected int64, fromEvents []domain.Event,
	toAccountID domain.AccountID, toExpected int64, toEvents []domain.Event,
) error {
	if len(fromEvents) == 0 || len(toEvents) == 0 {
		return ErrEmptyEventBatch
	}

	m.mu.Lock() // One lock owns BOTH streams — no other goroutine can touch either.
	defer m.mu.Unlock()

	// OCC check for the SOURCE stream.
	fromCurrent := int64(len(m.streams[fromAccountID]))
	if fromCurrent != fromExpected {
		return fmt.Errorf("%w: source account=%s, expected=%d but current=%d", ErrConcurrencyConflict, fromAccountID, fromExpected, fromCurrent)
	}
	// OCC check for the DESTINATION stream.
	toCurrent := int64(len(m.streams[toAccountID]))
	if toCurrent != toExpected {
		return fmt.Errorf("%w: dest account=%s, expected=%d but current=%d", ErrConcurrencyConflict, toAccountID, toExpected, toCurrent)
	}

	// Both checks passed — now commit both atomically.
	m.streams[fromAccountID] = append(m.streams[fromAccountID], fromEvents...)
	m.streams[toAccountID] = append(m.streams[toAccountID], toEvents...)
	return nil
}

// Load retrieves all events for an account stream in sequence order.
// Returns an empty slice (not an error) if no events exist for the account.
func (m *MemoryEventStore) Load(ctx context.Context, accountID domain.AccountID) ([]domain.Event, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	events := m.streams[accountID]
	if events == nil {
		return []domain.Event{}, nil
	}
	// Return a copy to prevent callers from mutating the internal slice.
	result := make([]domain.Event, len(events))
	copy(result, events)
	return result, nil
}

// LoadFrom retrieves events for an account with sequence_number > afterSeqNum.
// Pass afterSeqNum=0 to load all events (same as Load).
func (m *MemoryEventStore) LoadFrom(ctx context.Context, accountID domain.AccountID, afterSeqNum int64) ([]domain.Event, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []domain.Event
	for _, e := range m.streams[accountID] {
		if e.GetSequenceNumber() > afterSeqNum {
			result = append(result, e)
		}
	}
	if result == nil {
		return []domain.Event{}, nil
	}
	return result, nil
}

// LoadUpTo retrieves events for an account up to and including the given timestamp.
// This is the mechanism for point-in-time balance queries.
func (m *MemoryEventStore) LoadUpTo(ctx context.Context, accountID domain.AccountID, asOf time.Time) ([]domain.Event, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []domain.Event
	for _, e := range m.streams[accountID] {
		if !e.GetOccurredAt().After(asOf) { // Include events AT or BEFORE asOf
			result = append(result, e)
		}
	}
	return result, nil
}
