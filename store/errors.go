package store

import "errors"

var ErrConcurrencyConflict = errors.New("concurrency conflict: another writer modified this account stream; reload and retry")

// ErrAccountStreamNotFound is returned by Load when no events exist for the given account ID. This usually means the account was never opened.
var ErrAccountStreamNotFound = errors.New("account stream not found: no events for this account ID")

// ErrEmptyEventBatch is returned when Append is called with zero events. Appending nothing is a programmer error, not a runtime condition.
var ErrEmptyEventBatch = errors.New("cannot append an empty batch of events")

// ErrConcurrencyConflict is returned by Append when the expectedVersion caller provided no longer matches the latest sequence_number in the database.
// This means another writer appended an event to the same account stream between, when this handler read the state and when it tried to write.
// The caller MUST:
//   1. Reload the latest account state from the event store.
//   2. Re-validate their business invariants (e.g., is balance still sufficient?).
//   3. Retry the Append with the new expectedVersion.
//   4. Cap retries at 3 with exponential backoff.
//
// Do NOT suppress or ignore this error. It is the only thing standing between you and a double-spend bug.
