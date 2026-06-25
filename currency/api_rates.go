package currency

import (
	"context"
	"encoding/json"
	"fmt"
	"ledger/domain"
	"net/http"
	"time"
)

// LiveRateService fetches real exchange rates from the free Frankfurter API.
type LiveRateService struct {
	client *http.Client
}

func NewLiveRateService() *LiveRateService {
	return &LiveRateService{
		client: &http.Client{Timeout: 5 * time.Second},
	}
}

// GetRate fetches the real-time rate. Note: Frankfurter only gives latest daily rates, so 'asOf' is ignored here for simplicity.
func (l *LiveRateService) GetRate(ctx context.Context, from, to domain.Currency, asOf time.Time) (Rate, error) {
	url := fmt.Sprintf("https://api.frankfurter.app/latest?from=%s&to=%s", from, to)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return Rate{}, err
	}

	resp, err := l.client.Do(req)
	if err != nil {
		return Rate{}, fmt.Errorf("failed to fetch rate: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return Rate{}, fmt.Errorf("API returned status %d", resp.StatusCode)
	}

	var result struct { // ananymous struct to unmarshal the JSON response
		Rates map[string]float64 `json:"rates"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return Rate{}, fmt.Errorf("failed to parse rate: %w", err)
	}

	rate, ok := result.Rates[string(to)]
	if !ok {
		return Rate{}, fmt.Errorf("no rate found for %s→%s", from, to)
	}

	return Rate{From: from, To: to, Rate: rate, EffectiveAt: time.Now()}, nil
}

// Convert converts amount to toCurrency using the live rate.
func (l *LiveRateService) Convert(ctx context.Context, amount domain.Money, toCurrency domain.Currency, asOf time.Time) (domain.Money, Rate, error) {
	rate, err := l.GetRate(ctx, amount.Currency, toCurrency, asOf)
	if err != nil {
		return domain.Money{}, Rate{}, err
	}

	convertedMinorUnits := int64(float64(amount.Amount) * rate.Rate)
	if convertedMinorUnits <= 0 {
		return domain.Money{}, Rate{}, fmt.Errorf("converted amount is zero or negative: %d", convertedMinorUnits)
	}

	return domain.NewMoney(convertedMinorUnits, toCurrency), rate, nil
}
