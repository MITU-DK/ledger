// Package currency provides the ExchangeRateService for cross-currency transfers.
//
// THE ZERO-SUM CHALLENGE (from plan):
// A plain transfer debits 100 USD and credits 95 EUR.
// USD debits: 100. USD credits: 0. EUR debits: 0. EUR credits: 95.
// Neither side sums to zero → the double-entry invariant is BROKEN.
//
// THE SOLUTION: FX Clearing Account (a 4-leg transaction):
//  1. Debit Source     (100 USD) — source balance decreases
//  2. Credit FX/USD    (100 USD) — FX clearing account--> absorbs USD
//  3. Debit  FX/EUR    (95 EUR)  — FX clearing account--> releases EUR
//  4. Credit Dest      (95 EUR)  — destination balance increases
//
// USD legs: Debit 100, Credit 100 → nets to ZERO ✓
// EUR legs: Debit 95,  Credit 95  → nets to ZERO ✓
// The double-entry invariant is preserved across currencies.
package currency

import (
	"context"
	"fmt"
	"ledger/domain"
	"sync"
	"time"
)

// Rate --> an exchange rate between two currencies at a point in time.
type Rate struct {
	From        domain.Currency
	To          domain.Currency
	Rate        float64   // Units of To per 1 unit of From. e.g. USD→EUR: 0.92 means 1 USD = 0.92 EUR.
	EffectiveAt time.Time // When this rate became active.
}

// ExchangeRateService looks up FX rates at a specific point in time.
// The rate is locked-in at the time of the transaction and recorded in the event payload for full auditability — even if rates change later.
type ExchangeRateService interface {
	GetRate(ctx context.Context, from, to domain.Currency, asOf time.Time) (Rate, error)

	// converts an amount from one currency to another using the locked-in rate.
	Convert(ctx context.Context, amount domain.Money, toCurrency domain.Currency, asOf time.Time) (domain.Money, Rate, error)
}

// In-Memory Implementation

// MemoryRateService is a thread-safe in-memory ExchangeRateService.Used in tests and for demonstration. Rates are seeded via AddRate.
type MemoryRateService struct {
	mu    sync.RWMutex
	rates []Rate // stored in insertion order; we scan backwards for "most recent as-of"
}

func NewMemoryRateService() *MemoryRateService {
	return &MemoryRateService{}
}

// AddRate inserts a new exchange rate. Rates should be added in chronological order.
func (m *MemoryRateService) AddRate(from, to domain.Currency, rate float64, effectiveAt time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rates = append(m.rates, Rate{From: from, To: to, Rate: rate, EffectiveAt: effectiveAt})
}

// GetRate returns the most recent rate for the (from, to) pair that was effective at or before asOf.
func (m *MemoryRateService) GetRate(_ context.Context, from, to domain.Currency, asOf time.Time) (Rate, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	// Scan backwards to find the most recent matching rate.
	for i := len(m.rates) - 1; i >= 0; i-- {
		r := m.rates[i]
		if r.From == from && r.To == to && !r.EffectiveAt.After(asOf) {
			return r, nil
		}
	}
	return Rate{}, fmt.Errorf("no exchange rate found for %s→%s as of %s", from, to, asOf.Format(time.RFC3339))
}

// Convert converts amount to toCurrency using the rate effective at asOf.
// The converted amount is in minor units (cents).
func (m *MemoryRateService) Convert(ctx context.Context, amount domain.Money, toCurrency domain.Currency, asOf time.Time) (domain.Money, Rate, error) {
	rate, err := m.GetRate(ctx, amount.Currency, toCurrency, asOf)
	if err != nil {
		return domain.Money{}, Rate{}, err
	}

	// Convert: multiply the source minor units by the rate, round to nearest integer.
	// e.g. 10000 USD cents × 0.92 = 9200 EUR cents ($100 USD → $92 EUR)
	convertedMinorUnits := int64(float64(amount.Amount) * rate.Rate)
	if convertedMinorUnits <= 0 {
		return domain.Money{}, Rate{}, fmt.Errorf("converted amount is zero or negative: %d", convertedMinorUnits)
	}

	return domain.NewMoney(convertedMinorUnits, toCurrency), rate, nil
}

// FXClearingAccountID returns the system-level FX clearing account ID for a currency.
// e.g. the USD clearing account is "fx-clearing-USD".
// This account absorbs the source currency and releases the destination currency.
// It always AllowsOverdraft=true (it's a system account, not a customer account).
func FXClearingAccountID(currency domain.Currency) domain.AccountID {
	return domain.AccountID("fx-clearing-" + string(currency))
}
