package command

import "errors"

//Error Taxonomy
// These are the only errors that should ever leak out of this package.
// API handlers translate them into HTTP status codes.
// Never expose raw database errors (pq errors, sql errors) to callers.

var (
	// ErrAccountNotFound is returned when Load returns no events for an account.
	// Usually means OpenAccount was never called.
	ErrAccountNotFound = errors.New("account not found: no events exist for this account ID")

	// ErrAccountClosed is returned when a command targets a closed account.
	ErrAccountClosed = errors.New("account is closed: no transactions allowed")

	// ErrInsufficientFunds is returned when a debit would take an Asset account
	// below zero and AllowsOverdraft is false. most important business rule in the entire system.
	ErrInsufficientFunds = errors.New("insufficient funds: balance too low for this transaction")

	// ErrCurrencyMismatch is returned when a transfer involves accounts with
	// different currencies and no FX clearing entries are provided.
	ErrCurrencyMismatch = errors.New("currency mismatch: accounts use different currencies")

	// ErrTemporaryConflict is returned when all OCC retries are exhausted.
	// The caller should back off and retry later.
	ErrTemporaryConflict = errors.New("temporary conflict: too many concurrent writers; please retry")
)
