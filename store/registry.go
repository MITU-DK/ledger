package store

import (
	"encoding/json"
	"fmt"
	"ledger/domain"
	"time"
)

// Registry
// The registry solves the serialization problem:
// When we store an event as JSONB in Postgres, we lose the Go type information.
// The `event_type` TEXT column is the discriminator key.
// The registry maps that string key back to the correct Go struct on read.
//
// This is the Prototype pattern: each entry is a factory function that returns
// a pointer to a zero-value struct of the correct type, which json.Unmarshal
// then populates.

// eventFactory is a function that creates a zero-value instance of an event struct.
type eventFactory func() domain.Event

// registry maps the stable event type string to its factory function.
// When you add a new event type to domain/event.go, register it here.
// If you forget, LoadUpTo will return ErrUnknownEventType for that event.
var registry = map[string]eventFactory{
	"AccountOpened":        func() domain.Event { return &domain.AccountOpened{} }, //return function ,to get struct we have to run it.
	"AccountClosed":        func() domain.Event { return &domain.AccountClosed{} },
	"TransactionCommitted": func() domain.Event { return &domain.TransactionCommitted{} },
}

// ErrUnknownEventType is returned when the database contains an event_type string
// that has no corresponding factory in the registry. This can happen if:
//   - A new event type was added to domain but not registered here.
//   - Data from an older schema version is being read.
//
// Never panic on unknown event types; return this error and let the caller decide.
var ErrUnknownEventType = fmt.Errorf("unknown event type: not found in registry")

// Raw DB Row

// RawEvent is the shape of a single row from the ledger_events table.
type RawEvent struct {
	EventID        string          `json:"event_id"`
	AccountID      string          `json:"account_id"`
	EventType      string          `json:"event_type"`
	Payload        json.RawMessage `json:"payload"`
	SequenceNumber int64           `json:"sequence_number"`
	GlobalSequence int64           `json:"global_sequence"`
	OccurredAt     time.Time       `json:"occurred_at"`
	RecordedAt     time.Time       `json:"recorded_at"`
}

// Serialization

// marshalEvent serializes a domain.Event into the two columns stored in Postgres:
//   - event_type: the stable string discriminator (from GetEventType())
//   - payload:    the full JSON representation of the event struct
//
// We marshal the full event struct (including base fields) into payload.
// This keeps everything human-readable and inspectable directly in Postgres.
func MarshalEvent(e domain.Event) (eventType string, payload []byte, err error) {
	eventType = e.GetEventType()
	payload, err = json.Marshal(e)
	if err != nil {
		return "", nil, fmt.Errorf("marshal event %s: %w", eventType, err)
	}
	return eventType, payload, nil
}

// deserializeEvent reconstructs a domain.Event from a raw database row.
// It uses the registry to look up the correct Go type by event_type string,
// then unmarshals the JSONB payload into that type.
func DeserializeEvent(raw RawEvent) (domain.Event, error) {
	factory, ok := registry[raw.EventType] //factoy is a function,run it to get the struct.
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownEventType, raw.EventType)
	}
	event := factory() //event is noe empty struct of particular type. Create a zero-value instance of the correct concrete event type.

	// Unmarshal the payload JSON into it.
	if err := json.Unmarshal(raw.Payload, event); err != nil {
		return nil, fmt.Errorf("deserialize event %s (id=%s): %w", raw.EventType, raw.EventID, err)
	}

	return event, nil
}
