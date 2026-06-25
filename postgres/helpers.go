package postgres

import (
	"context"
	"errors"
	"fmt"
	"ledger/domain"
	"ledger/store"
)

// queryEvents is the shared scanning logic for--> Load and LoadUpTo.
// It scans rows from ledger_events and deserializes each one using the registry.
func (s *pgEventStore) queryEvents(ctx context.Context, query string, args ...interface{}) ([]domain.Event, error) {
	//talk to db over network and get multiple rows back.
	rows, err := s.db.QueryContext(ctx, query, args...) //the ? values in the sql query are replaced by args
	if err != nil {
		return nil, fmt.Errorf("query events: %w", err)
	}
	defer rows.Close() //to avoid the memory leak

	var events []domain.Event
	for rows.Next() { //iterating through all the events
		var raw store.RawEvent // a temporary struct to hold the event data
		err := rows.Scan(
			&raw.EventID,
			&raw.AccountID,
			&raw.EventType,
			&raw.Payload,
			&raw.SequenceNumber,
			&raw.GlobalSequence,
			&raw.OccurredAt,
			&raw.RecordedAt,
		)
		if err != nil {
			return nil, fmt.Errorf("scan event row: %w", err)
		}

		event, err := store.DeserializeEvent(raw)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("rows error: %w", err)
	}

	return events, nil
}

// isUniqueViolation checks if a Postgres error is a unique constraint violation (code 23505).
// We check the error string rather than casting to pq.Error to keep the dependency minimal.
func isUniqueViolation(err error) bool {
	// pq.Error has a Code field. We can type-assert to check it.
	// pq.ErrorCode "23505" is the SQLSTATE for unique_violation.
	type postgresError interface {
		Error() string
	}
	// Use errors.As to unwrap any wrapping and reach the pq.Error.
	var pqErr interface{ GetCode() string }

	if errors.As(err, &pqErr) {
		return pqErr.GetCode() == "23505"
	}
	// Fallback: check the error message string (less precise but reliable).
	return containsUniqueViolation(err.Error())
}

func containsUniqueViolation(msg string) bool {
	return len(msg) > 0 && (contains(msg, "23505") || contains(msg, "unique_violation") || contains(msg, "duplicate key"))
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 ||
		func() bool {
			for i := 0; i <= len(s)-len(substr); i++ {
				if s[i:i+len(substr)] == substr {
					return true
				}
			}
			return false
		}())
}
