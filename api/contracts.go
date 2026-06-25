// Package api defines the JSON request/response contracts for the HTTP API.
// Money is represented as an integer in minor units (cents/paise) — never floats.z & Timestamps are RFC 3339 strings.
package api

import "ledger/domain"

//Requests

type OpenAccountRequest struct {
	AccountID       string `json:"account_id"`   // caller supplies the UUID
	AccountType     string `json:"account_type"` // "ASSET" | "LIABILITY" | "EQUITY" | "REVENUE" | "EXPENSE"
	Currency        string `json:"currency"`
	AllowsOverdraft bool   `json:"allows_overdraft"`
	OwnerName       string `json:"owner_name"`
}

type DepositRequest struct {
	AmountMinorUnits int64  `json:"amount_minor_units"` // e.g. 1050 = $10.50
	Currency         string `json:"currency"`
}

type WithdrawRequest struct {
	AmountMinorUnits int64  `json:"amount_minor_units"`
	Currency         string `json:"currency"`
}

type TransferRequest struct {
	IdempotencyKey   string `json:"idempotency_key"`
	FromAccountID    string `json:"from_account_id"`
	ToAccountID      string `json:"to_account_id"`
	AmountMinorUnits int64  `json:"amount_minor_units"`
	Currency         string `json:"currency"`
	Description      string `json:"description"`
}

//Responses

type OpenAccountResponse struct {
	AccountID string `json:"account_id"`
}

type BalanceResponse struct {
	AccountID          string `json:"account_id"`
	BalanceMinorUnits  int64  `json:"balance_minor_units"`
	Currency           string `json:"currency"`
	IsOpen             bool   `json:"is_open"`
	LastSequenceNumber int64  `json:"last_sequence_number"`
}

type TransferResponse struct {
	Message string `json:"message"`
}

// AuditEntry is one line in the audit trail — one event, its running balance, and context.
// This is what makes event sourcing so powerful: the full history in a human-readable format.
type AuditEntry struct {
	SequenceNumber   int64  `json:"sequence_number"`
	OccurredAt       string `json:"occurred_at"`        // RFC 3339
	EventType        string `json:"event_type"`         // e.g. "TransactionCommitted"
	Description      string `json:"description"`        // e.g. "deposit", "transfer to account XYZ"
	AmountMinorUnits int64  `json:"amount_minor_units"` // the magnitude of this specific entry
	EntryType        string `json:"entry_type"`         // "DEBIT" | "CREDIT"
	RunningBalance   int64  `json:"running_balance"`    // balance AFTER this event — the ledger line
	Currency         string `json:"currency"`
}

type AuditResponse struct {
	AccountID string       `json:"account_id"`
	Entries   []AuditEntry `json:"entries"`
	// The final balance is just the last entry's RunningBalance, but provided for convenience.
	CurrentBalance int64  `json:"current_balance_minor_units"`
	Currency       string `json:"currency"`
}

// Error Response
// ErrorResponse is the single, consistent error shape returned by all endpoints.
// The `code` field is a machine-readable string (e.g. "INSUFFICIENT_FUNDS").
// The `message` is a human-readable description for users.
type ErrorResponse struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

//Helpers

// parseCurrency validates the currency string and returns a typed domain.Currency.
func parseCurrency(s string) (domain.Currency, bool) {
	switch domain.Currency(s) {
	case domain.USD, domain.INR, domain.EUR, domain.GBP:
		return domain.Currency(s), true
	default:
		return "", false
	}
}

// parseAccountType validates and returns a typed domain.AccountType.
func parseAccountType(s string) (domain.AccountType, bool) {
	switch domain.AccountType(s) {
	case domain.AssetAccount, domain.LiabilityAccount, domain.EquityAccount,
		domain.RevenueAccount, domain.ExpenseAccount:
		return domain.AccountType(s), true
	default:
		return "", false
	}
}
