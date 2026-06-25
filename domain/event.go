package domain

import "time"

type EventID string //for globally unique event identifiers (UUIDs).

// Event is the interface every domain event must satisfy.
// Events are immutable historical facts — they describe something that HAPPENED.
// They are never "commands" or "requests". They are past tense.
//
// Convention: name events in past tense — AccountOpened, TransactionCommitted, etc.
type Event interface {
	GetEventID() EventID // GetEventID returns the globally unique ID for this event.

	// GetAccountID returns the account this event belongs to.
	// All events in this ledger are scoped to an account stream.
	GetAccountID() AccountID

	// GetEventType returns a stable string discriminator used for
	// serialization/deserialization in the event store registry.
	// Example: "AccountOpened", "TransactionCommitted"
	GetEventType() string

	// GetOccurredAt returns the business timestamp of when the event occurred.
	// This is used for point-in-time queries. Distinct from recorded_at (DB timestamp).
	GetOccurredAt() time.Time

	// sequence number is per account, not global.
	// (OCC)-->to prevent two users/processes from updating the same data at the same time and corrupting it.
	GetSequenceNumber() int64 //replay events in order.Two deposits can happen almost at the same time.
}

// BaseEvent contains the common fields shared by all events.
// Exported so that json.Unmarshal can populate these fields when deserializing
// events retrieved from the Postgres event store.
// Concrete events embed this struct to satisfy most of the Event interface.
type BaseEvent struct {
	ID        EventID   `json:"event_id"`
	AccID     AccountID `json:"account_id"`
	Timestamp time.Time `json:"occurred_at"`
	SeqNum    int64     `json:"sequence_number"`
}

func (b BaseEvent) GetEventID() EventID      { return b.ID }
func (b BaseEvent) GetAccountID() AccountID  { return b.AccID }
func (b BaseEvent) GetOccurredAt() time.Time { return b.Timestamp }
func (b BaseEvent) GetSequenceNumber() int64 { return b.SeqNum }

// Concrete Event Types

// AccountOpened is emitted when a new ledger account is created.
// This is always the first event in any account's event stream (SequenceNumber=1).
type AccountOpened struct {
	BaseEvent
	AccountType     AccountType `json:"account_type"`
	Currency        Currency    `json:"currency"`
	AllowsOverdraft bool        `json:"allows_overdraft"`
	OwnerName       string      `json:"owner_name"` // Human-readable label for the audit trail.
}

func (e AccountOpened) GetEventType() string { return "AccountOpened" }

// AccountClosed is emitted when an account is permanently closed. After this event, no further transactions may be applied to this account.
type AccountClosed struct {
	BaseEvent
	Reason string `json:"reason"`
}

func (e AccountClosed) GetEventType() string { return "AccountClosed" }

// TransactionCommitted is the most important event in the system.
// It represents a COMPLETE, VALIDATED double-entry transaction.
// It carries ALL entries (both debit and credit legs) as a single atomic fact.
//
// WHY ONE EVENT INSTEAD OF TWO:
// Instead of emitting separate "FundsWithdrawn" and "FundsDeposited" events,
// we emit one TransactionCommitted event that contains both legs. This means
// the event log can NEVER contain a debit without a matching credit.
// The double-entry invariant is preserved at the event level, not just the DB level.
//
// For a transfer from Account A to Account B:
//
//	Entries: [
//	  {AccountID: A, EntryType: Debit,  Amount: 100 USD},
//	  {AccountID: B, EntryType: Credit, Amount: 100 USD},
//	]
//
// For a cross-currency transfer (FX Clearing pattern):
//
//	Entries: [
//	  {AccountID: UserA,      EntryType: Debit,  Amount: 100 USD},
//	  {AccountID: FXClearing, EntryType: Credit, Amount: 100 USD},
//	  {AccountID: FXClearing, EntryType: Debit,  Amount:  95 EUR},
//	  {AccountID: UserB,      EntryType: Credit, Amount:  95 EUR},
//	]
type TransactionCommitted struct {
	BaseEvent
	TransactionID TransactionID `json:"transaction_id"`
	Entries       []Entry       `json:"entries"`     // All legs of the double-entry transaction.
	Description   string        `json:"description"` // Human-readable memo for the audit trail.
	// ExchangeRate is non-zero only for cross-currency transactions.
	// It records the rate used AT THE TIME of the transaction (for auditability).
	ExchangeRate float64 `json:"exchange_rate,omitempty"`
}

func (e TransactionCommitted) GetEventType() string { return "TransactionCommitted" }
