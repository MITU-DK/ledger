package domain

import "fmt"

// AccountID is a typed string for account identifiers.
// Using a named type instead of bare string lets the Go compiler catch bugs
// where you accidentally pass an event ID, where an account ID is expected.
type AccountID string

// TransactionID is a typed string for transaction identifiers.
type TransactionID string

// AccountType is the classification of an account in the Chart of Accounts.
// This is NOT cosmetic. It determines which direction (debit/credit) increases
// or decreases the account balance. This is the foundation of double-entry.
//
// The Normal Balance rule:
//   - Assets:    increase on DEBIT,  decrease on CREDIT
//   - Liability: increase on CREDIT, decrease on DEBIT
//   - Equity:    increase on CREDIT, decrease on DEBIT
//   - Revenue:   increase on CREDIT, decrease on DEBIT
//   - Expense:   increase on DEBIT,  decrease on CREDIT
type AccountType string

const (
	// AssetAccount - e.g. a customer's checking account, cash on hand.
	// Positive balance means the holder owns value.
	AssetAccount AccountType = "ASSET"

	// LiabilityAccount - e.g. a loan the bank owes to a depositor.
	// Positive balance means the institution owes value.
	LiabilityAccount AccountType = "LIABILITY"

	// EquityAccount - e.g. retained earnings, owner's capital.
	EquityAccount AccountType = "EQUITY"

	// RevenueAccount - e.g. interest income, fee income.
	RevenueAccount AccountType = "REVENUE"

	// ExpenseAccount - e.g. operational costs.
	ExpenseAccount AccountType = "EXPENSE"
)

// Account defines a ledger account. Notice there is NO Balance field.
// Balance is always a DERIVED value, computed by replaying the event stream.
// Storing a mutable balance here is the root cause of most fintech bugs.
type Account struct {
	ID AccountID

	// Type determines the normal balance direction.
	Type AccountType

	// Currency is the denomination of this account.
	// All transactions to/from this account must match this currency
	// (unless using the FX Clearing Account pattern for cross-currency).
	Currency Currency

	// AllowsOverdraft controls whether the balance can go below zero.
	// For a standard checking account: false.
	// For a credit account or internal FX clearing account: true.
	AllowsOverdraft bool //Banks earn money from: Overdraft fees, Interest on the negative amount
}

// NewAccount creates a new Account with sensible defaults.
func NewAccount(id AccountID, accountType AccountType, currency Currency, allowsOverdraft bool) Account {
	return Account{
		ID:              id,
		Type:            accountType,
		Currency:        currency,
		AllowsOverdraft: allowsOverdraft,
	}
}

// String implements fmt.Stringer for readable debug output.
func (a Account) String() string {
	return fmt.Sprintf("Account{ID:%s, Type:%s, Currency:%s, AllowsOverdraft:%v}", a.ID, a.Type, a.Currency, a.AllowsOverdraft)
}
