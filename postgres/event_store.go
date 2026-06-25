// Package postgres contains the PostgreSQL implementation of the EventStore interface.
// It is the only package in the ledger that is allowed to speak directly to the database.
// All other packages talk to the store.EventStore interface.
package postgres

import (
	"context"
	"database/sql"
	"fmt"
	"ledger/domain"
	"ledger/store"
	"time"

	_ "github.com/lib/pq" // pq is the Postgres driver. The blank import, registers it with database/sql.
)

//Schema Migration

// MigrateSchema creates the ledger_events table and its constraints if they don't already exist. Call this once at server startup.
// The UNIQUE(account_id, sequence_number) constraint is the most important line in the entire schema. It is the database-level enforcement of Optimistic Concurrency Control.
// Without it, two concurrent goroutines could both insert sequence number 5 for the same account, and you would have a corrupted ledger.
const migrateSQL = `
CREATE TABLE IF NOT EXISTS ledger_events (
    event_id        TEXT        NOT NULL PRIMARY KEY,
    account_id      TEXT        NOT NULL,
    event_type      TEXT        NOT NULL,
    payload         JSONB       NOT NULL,
    sequence_number BIGINT      NOT NULL,
    global_sequence BIGSERIAL,
    occurred_at     TIMESTAMPTZ NOT NULL,
    recorded_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	
    CONSTRAINT uq_account_sequence UNIQUE (account_id, sequence_number)
);

-- Index to speed up Load() and LoadUpTo() queries which always filter by account_id.
CREATE INDEX IF NOT EXISTS idx_ledger_events_account_id ON ledger_events (account_id, sequence_number ASC);

-- Index to speed up LoadUpTo() queries which filter by account_id + occurred_at.
CREATE INDEX IF NOT EXISTS idx_ledger_events_account_time ON ledger_events (account_id, occurred_at ASC);

-- Snapshots table (Phase 7): one row per account, stores the latest projected state.
-- Deleting all rows here never corrupts the ledger — it just forces full replay from event 0.
CREATE TABLE IF NOT EXISTS snapshots (
    account_id      TEXT        NOT NULL PRIMARY KEY,
    sequence_number BIGINT      NOT NULL,
    state           JSONB       NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
`

//  This UNIQUE constraint is the heart of Optimistic Concurrency Control.
// If two concurrent writers both try to insert sequence 5 for account A, only one succeeds.
// The other gets a pq unique violation error, which we translate into ErrConcurrencyConflict.

//occurred_at -> When the business event happened (e.g. 9:01 AM)
//recorded_at -> When the DB saw it (e.g. 9:01:03 AM)
//Only occurred_at is immutable. recorded_at can be updated

// MigrateSchema runs the DDL to create the event store table and indexes. Safe to call on every startup (IF NOT EXISTS guards).
func MigrateSchema(db *sql.DB) error {
	_, err := db.Exec(migrateSQL)
	if err != nil {
		return fmt.Errorf("migrate schema: %w", err)
	}
	return nil
}

//EventStore Implementation

// pgEventStore is the PostgreSQL implementation of store.EventStore.
// It is unexported; callers access it through the store.EventStore interface.
type pgEventStore struct {
	db *sql.DB
}

// Append

// Append inserts a batch of new events into the account's event stream.
//
// OCC Mechanism:
//
//	The events slice must have sequence_numbers starting at expectedVersion+1.
//	The UNIQUE(account_id, sequence_number) constraint enforces this at the DB level.
//	If another writer has advanced the sequence since we read it, one of our INSERTs will violate the unique constraint and the whole transaction rolls back.
//	We catch that and return ErrConcurrencyConflict.
//
// Atomicity:
//
//	All events in the batch are inserted in a single DB transaction (BEGIN/COMMIT).--->Either all succeed or none do — no partial writes.
func (s *pgEventStore) Append(ctx context.Context, accountID domain.AccountID, expectedVersion int64, events []domain.Event) error {
	if len(events) == 0 {
		return store.ErrEmptyEventBatch
	}

	// Begin a SERIALIZABLE transaction. This is the strictest isolation level.
	// It prevents phantom reads and write skew anomalies that could slip through optimistic locking alone when two concurrent transfers share an account.
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return fmt.Errorf("begin transaction: %w", err)
	}

	defer func() { _ = tx.Rollback() }() // Always rollback if we return an error. No-op after Commit.

	for _, e := range events {
		eventType, payload, err := store.MarshalEvent(e)
		if err != nil {
			return err
		}

		const insertSQL = `
			INSERT INTO ledger_events
				(event_id, account_id, event_type, payload, sequence_number, occurred_at) VALUES ($1, $2, $3, $4, $5, $6)`

		_, err = tx.ExecContext(ctx, insertSQL, string(e.GetEventID()), string(accountID), eventType, payload, e.GetSequenceNumber(), e.GetOccurredAt())

		if err != nil {
			// Translate the raw Postgres unique violation into our typed error.
			// This is the boundary between infrastructure and domain.Callers should NEVER see raw pq errors.
			if isUniqueViolation(err) {
				return fmt.Errorf("%w: account=%s seq=%d", store.ErrConcurrencyConflict, accountID, e.GetSequenceNumber())
			}
			return fmt.Errorf("insert event: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		// SERIALIZABLE transactions can also fail at commit if Postgres detects
		// a serialization anomaly. Treat this as a concurrency conflict too.
		return fmt.Errorf("%w: serialization failure at commit: %s", store.ErrConcurrencyConflict, err)
	}

	return nil
}

// AppendMultiStream writes events to TWO account streams inside a single SERIALIZABLE transaction.
// The SERIALIZABLE isolation level additionally prevents write-skew anomalies
// that could occur if two concurrent transfers share an account and interleave  at the row level in ways that optimistic locking alone cannot catch.
func (s *pgEventStore) AppendMultiStream(
	ctx context.Context,
	fromAccountID domain.AccountID, fromExpectedVersion int64, fromEvents []domain.Event,
	toAccountID domain.AccountID, toExpectedVersion int64, toEvents []domain.Event,
) error {
	if len(fromEvents) == 0 || len(toEvents) == 0 {
		return store.ErrEmptyEventBatch
	}

	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelSerializable})
	if err != nil {
		return fmt.Errorf("begin multi-stream transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Insert all events for both streams inside the same transaction.
	// The UNIQUE(account_id, sequence_number) constraint provides OCC for each stream independently.
	allBatches := []struct {
		accountID domain.AccountID
		events    []domain.Event
	}{
		{fromAccountID, fromEvents},
		{toAccountID, toEvents},
	}

	const insertSQL = `
		INSERT INTO ledger_events
			(event_id, account_id, event_type, payload, sequence_number, occurred_at) VALUES ($1, $2, $3, $4, $5, $6)`

	for _, batch := range allBatches {
		for _, e := range batch.events {
			eventType, payload, err := store.MarshalEvent(e)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, insertSQL,
				string(e.GetEventID()), string(batch.accountID), eventType, payload, e.GetSequenceNumber(), e.GetOccurredAt())
			if err != nil {
				if isUniqueViolation(err) {
					return fmt.Errorf("%w: account=%s seq=%d", store.ErrConcurrencyConflict, batch.accountID, e.GetSequenceNumber())
				}
				return fmt.Errorf("insert event (multi-stream): %w", err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("%w: serialization failure at commit: %s", store.ErrConcurrencyConflict, err)
	}
	return nil
}

// Load retrieves ALL events for an account stream in sequence order.
// Used by the projector to reconstruct the current account state.
func (s *pgEventStore) Load(ctx context.Context, accountID domain.AccountID) ([]domain.Event, error) {
	const query = `
		SELECT event_id, account_id, event_type, payload, sequence_number, global_sequence, occurred_at, recorded_at
		FROM ledger_events  WHERE account_id = $1  ORDER BY sequence_number ASC`

	return s.queryEvents(ctx, query, string(accountID))
}

// LoadFrom retrieves events with sequence_number > afterSeqNum, in order.
// This is the critical method for snapshotting: only new events after the snapshot are fetched.
func (s *pgEventStore) LoadFrom(ctx context.Context, accountID domain.AccountID, afterSeqNum int64) ([]domain.Event, error) {
	const query = `
		SELECT event_id, account_id, event_type, payload, sequence_number, global_sequence, occurred_at, recorded_at
		FROM ledger_events
		WHERE account_id = $1 AND sequence_number > $2
		ORDER BY sequence_number ASC`

	return s.queryEvents(ctx, query, string(accountID), afterSeqNum)
}

// LoadUpTo retrieves events, for an account up to and including the given timestamp.
// This is how point-in-time balance queries work — there's no special logic needed,
// just filter the event stream by time and fold the result.
func (s *pgEventStore) LoadUpTo(ctx context.Context, accountID domain.AccountID, asOf time.Time) ([]domain.Event, error) {
	const query = `
		SELECT event_id, account_id, event_type, payload, sequence_number, global_sequence, occurred_at, recorded_at
		FROM ledger_events WHERE account_id = $1 AND occurred_at <= $2 ORDER BY sequence_number ASC`

	return s.queryEvents(ctx, query, string(accountID), asOf)
}

// NewPostgresEventStore creates a new PostgreSQL-backed EventStore.
// db must already be connected and healthy. Use MigrateSchema first.
func NewPostgresEventStore(db *sql.DB) store.EventStore {
	return &pgEventStore{db: db}
}
