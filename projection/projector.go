// Package projection implements the read side of the event-sourced ledger.
//
// This package answers ONE question: "What is the current state of an account?"
// It does this by loading all events for an account from the EventStore and "folding" them into an AccountState — computing the balance from scratch.
//
// DEPENDENCY RULE (from plan):
// projection imports domain and store. It does NOT import command or api. No cycles, ever.
package projection

import (
	"errors"
	"fmt"
	"ledger/domain"
)

// AccountState is the fully projected (derived) state of an account computed by folding all events in the account's stream.
//
// This is NOT stored in the database. It is always computed on the fly (or served from the ProjectionCache).
//
// KEY MENTAL MODEL:
//
//	AccountState.Balance is not "the balance column". It is a computed answer to the question "if I add up all the credits and debits in this account's
//	history, what number do I get?" There is no direct source for it in the DB.
type AccountState struct {
	AccountID       domain.AccountID
	AccountType     domain.AccountType
	Currency        domain.Currency
	AllowsOverdraft bool
	IsOpen          bool

	// Balance is the DERIVED current balance in minor units (cents/paise).
	// For an Asset account: positive = account holder owns value.
	// For a Liability account: positive = institution owes value to holder.
	Balance domain.Money

	// LastSequenceNumber is the sequence_number of the last event that was applied to produce this state.
	// This is passed as expectedVersion to EventStore.Append() to enable OCC.
	LastSequenceNumber int64
}

var (
	// ErrAccountNotOpen is returned when an operation is attempted on an account that has not yet been opened (no AccountOpened event in stream).
	ErrAccountNotOpen = errors.New("account not open: no AccountOpened event found in stream")

	// ErrAccountClosed is returned when an operation is attempted on an account whose stream contains an AccountClosed event.
	ErrAccountClosed = errors.New("account is closed: no further transactions allowed")
)

// Project computes the AccountState for an account by folding its event stream.
//
// This is a LEFT FOLD: it starts from a zero-value state and applies each event in sequence order, building up the final state incrementally.
//
//	State(0) = {}
//	State(1) = apply(State(0), Event[1])
//	State(2) = apply(State(1), Event[2])
//	...
//	State(N) = apply(State(N-1), Event[N])  ← this is the current state
//
// PURE FUNCTION: Project has NO side effects and NO database calls.
// It only takes a slice and returns a struct. This makes it trivially testable and safe to call from any goroutine concurrently.
//
// POINT-IN-TIME QUERIES:
//
//	Because LoadUpTo(asOf) filters events by timestamp BEFORE calling Project, you get point-in-time balance for free.
//
// There is no special logic here. The event store and the projector compose naturally.
func Project(events []domain.Event) (AccountState, error) {
	return ProjectFrom(AccountState{}, events)
}

// ProjectFrom folds events onto an existing starting state.
// This is the key function for snapshotting: instead of always starting from the
// zero state (event 0), we start from a snapshot state and fold only new events.
//
//	ProjectFrom(snapshot.State, newEvents) == Project(allEvents)
//
// Both sides produce identical results — snapshotting is a pure optimisation.
func ProjectFrom(start AccountState, events []domain.Event) (AccountState, error) {
	state := start
	for _, e := range events {
		var err error
		state, err = applyEvent(state, e)
		if err != nil {
			return AccountState{}, fmt.Errorf("apply event (seq=%d type=%s): %w", e.GetSequenceNumber(), e.GetEventType(), err)
		}
	}
	return state, nil
}


// applyEvent (The Dispatch Table)

// applyEvent applies a single event to the current AccountState and returns the new state. This is the core of the fold.
// It uses a type switch as a dispatch table — each event type has its own handler that knows how to update the state.
// DESIGN NOTE: We return a NEW state (value semantics), never modifying the input. This keeps the fold safe and predictable.
func applyEvent(state AccountState, e domain.Event) (AccountState, error) {
	switch evt := e.(type) {
	case *domain.AccountOpened:
		return applyAccountOpened(state, evt), nil

	case *domain.AccountClosed:
		return applyAccountClosed(state, evt), nil

	case *domain.TransactionCommitted:
		return applyTransactionCommitted(state, evt)

	default:
		// Unknown event types are IGNORED (not errored) by the projector.
		// This is intentional: if a new event type is added to the domain,
		// old projectors can still function by simply not understanding it.
		// Update the sequence number so OCC stays correct.
		state.LastSequenceNumber = e.GetSequenceNumber()
		return state, nil
	}
}

// applyAccountOpened handles the first event in every account stream. It initializes the AccountState from scratch.
func applyAccountOpened(state AccountState, e *domain.AccountOpened) AccountState {
	state.AccountID = e.GetAccountID()
	state.AccountType = e.AccountType
	state.Currency = e.Currency
	state.AllowsOverdraft = e.AllowsOverdraft
	state.IsOpen = true
	state.Balance = domain.NewMoney(0, e.Currency) // Balance starts at zero in the account's currency.
	state.LastSequenceNumber = e.GetSequenceNumber()
	return state
}

// applyAccountClosed marks the account as closed. After this event, the command handler will refuse further transactions.
func applyAccountClosed(state AccountState, e *domain.AccountClosed) AccountState {
	state.IsOpen = false
	state.LastSequenceNumber = e.GetSequenceNumber()
	return state
}

// applyTransactionCommitted is the most important apply function.
// It loops over all Entries in the TransactionCommitted event and applies each one that belongs to THIS account only , updating the balance accordingly.
//
// BALANCE DERIVATION RULES (from plan):
// The direction a posting affects balance depends on BOTH the EntryType AND the AccountType.
// This is the Normal Balance rule from double-entry accounting.
//
// EXAMPLE
//
//	Customer checking account (Asset): receiving a CREDIT (deposit) increases balance.
//	Loan account (Liability): receiving a CREDIT (borrowed money) increases balance.
func applyTransactionCommitted(state AccountState, e *domain.TransactionCommitted) (AccountState, error) {
	for _, entry := range e.Entries {
		if entry.AccountID != state.AccountID { // Only process entries that belong to this account's stream.
			continue
		}

		delta, err := balanceDelta(state.AccountType, entry.EntryType, entry.Amount)
		if err != nil {
			return state, err
		}

		newBalance, err := state.Balance.Add(delta)
		if err != nil {
			// Currency mismatch — this should never happen if commands validate correctly.
			return state, fmt.Errorf("currency mismatch in transaction %s: %w", e.TransactionID, err)
		}
		state.Balance = newBalance
	}

	state.LastSequenceNumber = e.GetSequenceNumber()
	return state, nil
}

// balanceDelta returns the signed Money amount that should be ADDED to the account's running balance, given the account type and entry type.
// This encodes the Normal Balance rule. The result may be negative (a debit on an Asset account decreases the balance; a credit increases it).
func balanceDelta(accountType domain.AccountType, entryType domain.EntryType, amount domain.Money) (domain.Money, error) {
	switch accountType {
	case domain.AssetAccount, domain.ExpenseAccount:
		// Normal balance is Debit. Debits increase, Credits decrease.
		if entryType == domain.Debit {
			return amount, nil // +amount
		}
		return amount.Negate(), nil // -amount

	case domain.LiabilityAccount, domain.EquityAccount, domain.RevenueAccount:
		// Normal balance is Credit. Credits increase, Debits decrease.
		if entryType == domain.Credit {
			return amount, nil // +amount
		}
		return amount.Negate(), nil // -amount

	default:
		return domain.Money{}, fmt.Errorf("unknown account type: %s", accountType)
	}
}
