package snapshot

import (
	"context"
	"database/sql"
	"fmt"
	"ledger/domain"
	"time"
)

// SnapshotMigrateSQL creates the snapshots table, called from postgres.MigrateSchema at server startup.
//
// Design notes:
//   - One row per account (the latest snapshot only — we don't keep history of snapshots).
//   - ON CONFLICT DO UPDATE means Save() is an upsert — no separate insert/update logic.
//   - sequence_number allows the SnapshotLoader to load only events AFTER this point.
const SnapshotMigrateSQL = `
CREATE TABLE IF NOT EXISTS snapshots (
    account_id      TEXT        NOT NULL PRIMARY KEY,
    sequence_number BIGINT      NOT NULL,
    state           JSONB       NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
`

type pgSnapshotStore struct { //Postgres implementation of SnapshotStore
	db *sql.DB
}

func NewPostgresSnapshotStore(db *sql.DB) SnapshotStore { //creates a Postgres-backed SnapshotStore.
	return &pgSnapshotStore{db: db}
}

// Save--> upserts a snapshot for the given account.If a snapshot already exists for this account, it is overwritten.
func (p *pgSnapshotStore) Save(ctx context.Context, snap Snapshot) error {
	stateJSON, err := MarshalState(snap.State)
	if err != nil {
		return fmt.Errorf("marshal snapshot state: %w", err)
	}
	const q = `
		INSERT INTO snapshots (account_id, sequence_number, state, created_at)
		VALUES ($1, $2, $3, $4) ON CONFLICT (account_id) DO UPDATE
		SET sequence_number = EXCLUDED.sequence_number,
		    state           = EXCLUDED.state,
		    created_at      = EXCLUDED.created_at
	`
	_, err = p.db.ExecContext(ctx, q, string(snap.AccountID), snap.SequenceNumber, stateJSON, time.Now().UTC())
	if err != nil {
		return fmt.Errorf("save snapshot: %w", err)
	}
	return nil
}

// Load retrieves the latest snapshot for an account. Returns (zero, false, nil) if no snapshot exists.
func (p *pgSnapshotStore) Load(ctx context.Context, accountID domain.AccountID) (Snapshot, bool, error) {
	const q = `
		SELECT account_id, sequence_number, state, created_at
		FROM snapshots WHERE account_id = $1
	`
	row := p.db.QueryRowContext(ctx, q, string(accountID))

	var (
		accID     string
		seqNum    int64
		stateJSON []byte
		createdAt time.Time
	)
	err := row.Scan(&accID, &seqNum, &stateJSON, &createdAt)
	if err == sql.ErrNoRows {
		return Snapshot{}, false, nil
	}
	if err != nil {
		return Snapshot{}, false, fmt.Errorf("load snapshot: %w", err)
	}
	state, err := UnmarshalState(stateJSON)

	if err != nil {
		return Snapshot{}, false, fmt.Errorf("unmarshal snapshot: %w", err)
	}

	return Snapshot{
		AccountID:      domain.AccountID(accID),
		SequenceNumber: seqNum,
		State:          state,
		CreatedAt:      createdAt,
	}, true, nil
}
