package domain

import (
	"errors"
	"fmt"
)

// EntryType distinguishes which side of the ledger an entry belongs to.
// This is the fundamental left/right split of double-entry bookkeeping.
//
// Mnemonic: DEAD CLIC
//
//	Debits increase: Expenses, Assets, Dividends
//	Credits increase: Liabilities, Income (Revenue), Capital (Equity)
type EntryType string

const (
	// Debit represents the left side of the accounting equation.
	// Increases Asset and Expense accounts. Decreases Liability, Equity, Revenue.
	Debit  EntryType = "DEBIT"
	Credit EntryType = "CREDIT"
	// Credit represents the right side of the accounting equation.
	// Increases Liability, Equity, Revenue accounts. Decreases Asset and Expense.
)

// Entry is a single line in a journal entry (transaction).-->Each entry touches exactly ONE account.
//
// Example — a $50 deposit to a customer's checking account:
//
//	Entry{AccountID: "cash-vault",    EntryType: Debit,  Amount: Money{5000, USD}}
//	Entry{AccountID: "customer-acct", EntryType: Credit, Amount: Money{5000, USD}}
type Entry struct {
	AccountID AccountID `json:"account_id"`
	EntryType EntryType `json:"entry_type"`
	Amount    Money     `json:"amount"` // Always positive. Direction is determined by EntryType.
}

// Transaction is an atomic group of entries.
// A valid transaction ALWAYS has at least two entries
// and the sum of all debit amounts must EXACTLY equal the sum of all credit amounts.
//
// This is the core invariant of double-entry bookkeeping.
// It represents a single business event (e.g. "transfer", "deposit").
type Transaction struct {
	ID          TransactionID
	Entries     []Entry
	Description string // Description is optional, human-readable context for the audit trail.
}

// Sentinel errors for domain-level validation failures.
var (
	// ErrEmptyTransaction is returned when a transaction has no entries.
	ErrEmptyTransaction = errors.New("transaction must have at least two entries")

	// ErrSingleEntry is returned when a transaction has only one entry.
	// Single-entry bookkeeping is disallowed by this ledger.
	ErrSingleEntry = errors.New("transaction must have at least two entries for double-entry")

	// ErrImbalancedTransaction is the most important error in the system.
	// It means the total debits do not equal total credits. If this is ever bypassed, your ledger is no longer self-balancing.
	ErrImbalancedTransaction = errors.New("transaction is imbalanced: total debits must equal total credits")

	// ErrMixedCurrencies is returned when entries in the same currency bucket (e.g., all USD entries) don't balance to zero.
	// For cross-currency transfers,the FX Clearing Account pattern must be used to ensure each currency's entries independently sum to zero.
	ErrMixedCurrencies = errors.New("transaction has mixed currencies without FX clearing entries; each currency must independently balance to zero")

	// ErrNonPositiveEntryAmount is returned when an entry has a zero or negative amount.
	// Amounts in entries are always positive; direction is set by EntryType.
	ErrNonPositiveEntryAmount = errors.New("entry amount must be positive; use EntryType to indicate direction")
)

// Validate enforces the double-entry invariant.
//
// Rules:
//  1. Must have at least 2 entries.
//  2. Every entry amount must be positive (direction is in EntryType).
//  3. For each currency present, the sum of debits must equal the sum of credits.
//     This handles both same-currency and cross-currency (FX Clearing) transactions.
//
// This function is your first and most critical guard.
// It is called BEFORE anything touches the database.
func (t Transaction) Validate() error {
	if len(t.Entries) < 2 {
		return ErrSingleEntry
	}
	// Validate each entry's amount is positive.
	for _, e := range t.Entries {
		if !e.Amount.IsPositive() {
			return fmt.Errorf("%w: account %s has amount %s", ErrNonPositiveEntryAmount, e.AccountID, e.Amount)
		}
	}
	// For each currency, calculate net (debits - credits).
	// A perfectly balanced transaction will have net=0 for every currency.
	// This naturally handles multi-currency (FX Clearing) transactions:
	// USD entries must net to 0, EUR entries must net to 0 — independently.

	type net struct { //temporary little structure called net (short for "net amount"
		debits  int64
		credits int64
	}
	nets := make(map[Currency]*net) // For every currency, we will keep track of two numbers:

	for _, e := range t.Entries {
		if _, ok := nets[e.Amount.Currency]; !ok { //if not already tracking that currency,
			nets[e.Amount.Currency] = &net{} //create a fresh net scorecard for this currency.
		}
		switch e.EntryType {
		case Debit:
			nets[e.Amount.Currency].debits += e.Amount.Amount
		case Credit:
			nets[e.Amount.Currency].credits += e.Amount.Amount
		}
	}

	for currency, n := range nets {
		if n.debits != n.credits {
			return fmt.Errorf("%w: currency %s has debits=%d, credits=%d (difference=%d)", ErrImbalancedTransaction, currency, n.debits, n.credits, n.debits-n.credits)
		}
	}

	return nil
}

// NewTransfer creates a simple same-currency transfer Transaction between two accounts ,amount must be in minor units (cents).
// This is a convenience constructor — the real validation still goes through Validate().
func NewTransfer(id TransactionID, from, to AccountID, amount Money, description string) Transaction {
	return Transaction{
		ID: id,
		Entries: []Entry{
			{AccountID: from, EntryType: Debit, Amount: amount},
			{AccountID: to, EntryType: Credit, Amount: amount},
		},
		Description: description,
	}
}
