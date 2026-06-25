package projection

import (
	"context"
	"ledger/domain"
	"ledger/store"
	"time"
)

//ProjectionCache Interface

// ProjectionCache defines the contract for caching projected AccountStates.
// The cache is a read-through layer that sits in front of the event store.
//
// HOW IT FITS INTO THE SYSTEM:
//  1. Read path: Check cache → if HIT, return immediately (no DB needed).
//     if MISS, load events from DB, fold, cache result.
//  2. Write path: After Append() succeeds → Invalidate the cache for that account.
//     The next read will re-project from the new full event stream.
//
// Starting with an in-memory implementation backed by sync.Map.
// This is safe for a single-server deployment.
// For multi-instance deployments,replace with a Redis-backed implementation — the interface stays the same.
type ProjectionCache interface {
	// Get returns the cached AccountState for an account, if it exists.The bool is false on a cache miss.
	Get(accountID domain.AccountID) (AccountState, bool)
	Set(accountID domain.AccountID, state AccountState) // Set stores an AccountState in the cache.
	Invalidate(accountID domain.AccountID)
	// Invalidate removes an account's cached state.
	// Must be called immediately after any successful Append() to that account's stream.
}



// Loader composes the EventStore and ProjectionCache to provide a single
// function for reading account state. It is the entry point for the read path.
//
// Callers (command handlers, API handlers) should use Loader instead of
// calling the event store and projector directly.
type Loader struct {
	store store.EventStore
	cache ProjectionCache
}

// NewLoader creates a Loader that composes the event store and cache.
func NewLoader(s store.EventStore, c ProjectionCache) *Loader {
	return &Loader{store: s, cache: c}
}

// Load returns the current AccountState for an account.
// Cache hit: returns immediately without touching the database.
// Cache miss: loads full event stream, folds, caches, returns.
func (l *Loader) Load(ctx context.Context, accountID domain.AccountID) (AccountState, error) {
	// 1. Check cache first.
	if state, ok := l.cache.Get(accountID); ok {
		return state, nil // fast path — no DB needed
	}

	// 2. Cache miss: replay from event store.
	events, err := l.store.Load(ctx, accountID)
	if err != nil {
		return AccountState{}, err
	}

	// 3. Fold the events into state.
	state, err := Project(events)
	if err != nil {
		return AccountState{}, err
	}

	// 4. Populate the cache for next time.
	l.cache.Set(accountID, state)

	return state, nil
}

// LoadAsOf returns the AccountState for an account as of a specific point in time.
// This is the point-in-time query mechanism from the plan.
// NOTE: Point-in-time results are NOT cached — they are always fresh from the DB.
// This prevents stale historical answers from being served from cache.
func (l *Loader) LoadAsOf(ctx context.Context, accountID domain.AccountID, asOf time.Time) (AccountState, error) {
	events, err := l.store.LoadUpTo(ctx, accountID, asOf)
	if err != nil {
		return AccountState{}, err
	}
	return Project(events)
}

// Invalidate clears the cached state for an account.
// The command handler MUST call this after every successful Append().
func (l *Loader) Invalidate(accountID domain.AccountID) {
	l.cache.Invalidate(accountID)
}
