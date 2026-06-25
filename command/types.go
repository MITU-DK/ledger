package command

import "ledger/domain"

// OpenAccountCommand opens a new account. This is the first event in every
// account's event stream. Without it, no transactions are possible.
type OpenAccountCommand struct {
	AccountID       domain.AccountID
	AccountType     domain.AccountType
	Currency        domain.Currency
	AllowsOverdraft bool
	OwnerName       string // Human-readable label for the audit trail.
}

// DepositCommand credits money into an account from an external source.
// "External" means: this command creates a TransactionCommitted with two legs —
// a Debit on the system's "External-Inflow" clearing account, and a Credit on the target account.
type DepositCommand struct {
	AccountID domain.AccountID
	Amount    domain.Money
}

// WithdrawCommand debits money from an account to an external destination.
// Creates the mirror image of DepositCommand.
type WithdrawCommand struct {
	AccountID domain.AccountID
	Amount    domain.Money
}

// TransferCommand moves money from one internal account to another.
// This is the hardest command — it touches TWO account streams atomically.
// The IdempotencyKey makes it safe to retry on network failure.
type TransferCommand struct {
	IdempotencyKey string // UUID supplied by the caller.
	FromAccountID  domain.AccountID
	ToAccountID    domain.AccountID
	Amount         domain.Money
	Description    string
}
