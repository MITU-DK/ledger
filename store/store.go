// Package store defines the EventStore interface — the append-only log that is the single source of truth for all account state in the ledger.
//
// The store package imports domain, but domain imports nothing internal.
// This respects the strict dependency rule from the plan.
package store

import (
	"context"
	"ledger/domain"
	"time"
)

// EventStore is the contract for appending and loading domain events.
// Every implementation (Postgres, in-memory) must satisfy this interface.
//
// Design principles:
//   - Append-only: events are never deleted or modified.
//   - Optimistic Concurrency Control (OCC): the expectedVersion argument to Append prevents lost updates without using pessimistic row locks.
//   - Stream-partitioned: each account has its own ordered sequence of events.
type EventStore interface {
	// Append adds new events to an account's event stream atomically.
	//
	// expectedVersion is the sequence_number of the last event the caller read.
	// If another writer has already appended events to this stream since then,
	// the database UNIQUE(account_id, sequence_number) constraint will fire and
	// Append returns ErrConcurrencyConflict. The caller must then reload state and retry.
	//
	// Pass expectedVersion=0 when opening a new account (stream doesn't exist yet).
	Append(ctx context.Context, accountID domain.AccountID, expectedVersion int64, events []domain.Event) error

	// AppendMultiStream writes events to TWO account streams inside a single atomic transaction.— either both happen or neither does.
	// Without this, two separate Append calls could leave the ledger in a half-written stateif the process crashes between the first and second call.
	// Both OCC checks happen inside the same transaction:
	//   - fromExpectedVersion is checked against the source stream.
	//   - toExpectedVersion is checked against the destination stream.
	// If either check fails, the whole transaction rolls back → ErrConcurrencyConflict.
	AppendMultiStream(
		ctx context.Context,
		fromAccountID domain.AccountID, fromExpectedVersion int64, fromEvents []domain.Event,
		toAccountID domain.AccountID, toExpectedVersion int64, toEvents []domain.Event,
	) error

	// Load retrieves ALL events for an account stream, in sequence order. The returned slice is used by the projector to reconstruct current state.
	Load(ctx context.Context, accountID domain.AccountID) ([]domain.Event, error)

	// LoadFrom retrieves events for an account stream with sequence_number > afterSeqNum.
	// This is the key method for snapshotting: instead of replaying from event 0,
	// the SnapshotLoader loads the snapshot state, then calls LoadFrom(snapshot.SequenceNumber)
	// to get only the new events and fold them on top.
	// Pass afterSeqNum=0 to load all events (equivalent to Load).
	LoadFrom(ctx context.Context, accountID domain.AccountID, afterSeqNum int64) ([]domain.Event, error)

	// e.g., "what was the balance of account X last Tuesday at 3pm?"
	LoadUpTo(ctx context.Context, accountID domain.AccountID, asOf time.Time) ([]domain.Event, error)
}

