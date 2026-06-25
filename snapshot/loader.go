// Package snapshot--> also provides the SnapshotLoader — the production-ready
// A replacement for projection.Loader that uses snapshots as a read optimization.
package snapshot

import (
	"context"
	"fmt"
	"ledger/domain"
	"ledger/projection"
	"ledger/store"
	"time"
)

// SnapshotThreshold controls how many new events must accumulate after the last snapshot before a new snapshot is written.
// A lower value means more frequent snapshots (faster reads, more writes).
// A higher value means less frequent snapshots (slower cold reads, fewer writes).
// Start with 100 as the plan specifies.
const SnapshotThreshold = 100

// It composes the EventStore, ProjectionCache, and SnapshotStore to give  sub-linear (O(events since last snapshot)) read performance.
//
// HOW IT WORKS (on a cache miss):
//  1. Check the SnapshotStore for the latest snapshot.
//  2. If snapshot exists: call LoadFrom(snapshot.SequenceNumber) to get only new events.
//     Fold the new events ON TOP of the snapshot state — not from zero.
//  3. If no snapshot: fall back to full replay (Load all events from event 0).
//  4. After folding, if we accumulated >= SnapshotThreshold new events, write a new snapshot.
//  5. Cache the result for the next request.
//
// CACHE INVALIDATION EDGE CASE (documented in plan):
// When the cache is invalidated (after any write), the NEXT Load() call will check the SnapshotStore first.
// This means after a restart or cache flush, we always recover from the latest snapshot, never from event 0 unnecessarily.
type SnapshotLoader struct {
	events    store.EventStore //this is actually the postgresqlEventStore
	snapshots SnapshotStore    //l.snapshots is actually the pgSnapshotStore
	cache     projection.ProjectionCache
}

func NewSnapshotLoader(events store.EventStore, snaps SnapshotStore, cache projection.ProjectionCache) *SnapshotLoader {
	return &SnapshotLoader{events: events, snapshots: snaps, cache: cache}
}

// Load returns the current AccountState, using a snapshot as a starting point if available.
// This is the method that command handlers and API handlers call for every read.
func (l *SnapshotLoader) Load(ctx context.Context, accountID domain.AccountID) (projection.AccountState, error) {
	// 1. Fast path: check the in-memory cache first.
	if state, ok := l.cache.Get(accountID); ok {
		return state, nil
	}

	// 2. Cache miss: try to load from snapshot.
	snap, hasSnap, err := l.snapshots.Load(ctx, accountID)
	if err != nil {
		return projection.AccountState{}, fmt.Errorf("load snapshot: %w", err)
	}

	var startState projection.AccountState
	var afterSeqNum int64

	if hasSnap { // Start the fold from the snapshot state — not from zero.
		startState = snap.State
		afterSeqNum = snap.SequenceNumber
	}
	// If no snapshot, startState is the zero value and afterSeqNum=0 means "load all events".

	// 3. Load only the events AFTER the snapshot sequence number.
	newEvents, err := l.events.LoadFrom(ctx, accountID, afterSeqNum)
	if err != nil {
		return projection.AccountState{}, fmt.Errorf("load events from %d: %w", afterSeqNum, err)
	}

	// 4. Fold the new events on top of the starting state. in projector.go
	state, err := projection.ProjectFrom(startState, newEvents)
	if err != nil {
		return projection.AccountState{}, fmt.Errorf("project from snapshot: %w", err)
	}

	// 5.We take a snapshot if enough new events have accumulated since the last one.
	newEventCount := int64(len(newEvents))
	if newEventCount >= SnapshotThreshold {
		newSnap := Snapshot{
			AccountID:      accountID,
			SequenceNumber: state.LastSequenceNumber,
			State:          state,
		}
		// Write asynchronously — don't let a slow snapshot write block the read response.
		// Errors are non-fatal: the worst case is we skip a snapshot and replay more events next time.
		go func() {
			if saveErr := l.snapshots.Save(context.Background(), newSnap); saveErr != nil {
				// In production, log this. For now, silently ignore.
				_ = saveErr
			}
		}() //l.snapshots is actually the pgSnapshotStore
	}

	// 6. Populate the cache.
	l.cache.Set(accountID, state)
	return state, nil
}

// LoadAsOf returns the AccountState as of a specific point in time.
// Point-in-time queries are NOT served from cache or snapshots —
// they always replay from the event store directly to ensure correctness.
func (l *SnapshotLoader) LoadAsOf(ctx context.Context, accountID domain.AccountID, asOf time.Time) (projection.AccountState, error) {
	events, err := l.events.LoadUpTo(ctx, accountID, asOf)
	if err != nil {
		return projection.AccountState{}, err
	}
	return projection.Project(events)
}

// Invalidate clears the cache for an account.
// Must be called after every successful write to this account's event stream.
// On the next Load(), the SnapshotLoader will recover from the latest snapshot.
func (l *SnapshotLoader) Invalidate(accountID domain.AccountID) {
	l.cache.Invalidate(accountID)
}
