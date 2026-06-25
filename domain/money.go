// Package domain contains the core business logic of the ledger.
// It has zero external dependencies — no database, no HTTP, no framework.
// Every type and rule here is a direct translation of real accounting concepts.
package domain

import (
	"errors"
	"fmt"
)

// Currency is an ISO 4217 currency code, e.g. "USD", "INR", "EUR".
// Using a named type prevents accidentally mixing bare strings with currency codes.
type Currency string

const (
	USD Currency = "USD"
	INR Currency = "INR"
	EUR Currency = "EUR"
	GBP Currency = "GBP"
)

// ErrCurrencyMismatch is returned when arithmetic is attempted between
// two Money values of different currencies. You must never silently convert.
var ErrCurrencyMismatch = errors.New("currency mismatch: cannot operate on two different currencies")

// Money represents an amount of money in the smallest indivisible unit of a currency (e.g. cents for USD, paise for INR).
//
// WHY INTEGER ONLY: Floating-point numbers like float64 cannot represent 0.1 exactly in binary.
// When you do 0.1 + 0.2 in float64, you get 0.30000000000000004, not 0.30. That bug in a banking system is catastrophic.
// We use int64 (units of cents) to keep math exact.
//
// Money is IMMUTABLE. All arithmetic methods return a NEW Money value. Never modify Amount directly.
type Money struct {
	Amount   int64    `json:"amount"`   // Amount is stored in minor units (cents, paise).
	Currency Currency `json:"currency"` // e.g., $10.50 is stored as Amount=1050, Currency="USD"
}

// NewMoney creates a Money value. amount is in minor units (cents, paise).
func NewMoney(amount int64, currency Currency) Money {
	return Money{Amount: amount, Currency: currency}
}

// Add returns a new Money representing the sum of m and other. Returns an error if currencies differ.
func (m Money) Add(other Money) (Money, error) {
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: got %s and %s", ErrCurrencyMismatch, m.Currency, other.Currency)
	}
	return Money{Amount: m.Amount + other.Amount, Currency: m.Currency}, nil
}

// Subtract returns a new Money representing m minus other. Returns an error if currencies differ.
// Note: result CAN be negative — that's intentional.
// The account-level overdraft--> checks happen in the command handler, not here.
func (m Money) Subtract(other Money) (Money, error) {
	if m.Currency != other.Currency {
		return Money{}, fmt.Errorf("%w: got %s and %s", ErrCurrencyMismatch, m.Currency, other.Currency)
	}
	return Money{Amount: m.Amount - other.Amount, Currency: m.Currency}, nil
}

func (m Money) IsZero() bool { // IsZero returns true if the amount is exactly 0.
	return m.Amount == 0
}

func (m Money) IsNegative() bool { // IsNegative returns true if the amount is less than 0.
	return m.Amount < 0
}

func (m Money) IsPositive() bool { // IsPositive returns true if the amount is greater than 0.
	return m.Amount > 0
}

func (m Money) Negate() Money { // Negate returns a new Money with the sign flipped.
	return Money{Amount: -m.Amount, Currency: m.Currency} // e.g., Negate of 1000 USD = -1000 USD.
}

func (m Money) String() string { // String formats Money for display. e.g., "1050 USD"
	return fmt.Sprintf("%d %s", m.Amount, m.Currency) // For human-readable display, divide Amount by 100 to get major units.
}
