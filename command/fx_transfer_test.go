package command_test

import (
	"context"
	"ledger/command"
	"ledger/currency"
	"ledger/domain"
	"ledger/projection"
	"ledger/store"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/redis/go-redis/v9"
)

func newFXSetup(t *testing.T) (*command.FXHandler, *currency.MemoryRateService, store.EventStore, *projection.Loader) {
	t.Helper()
	s := store.NewMemoryEventStore()
	redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	cache := projection.NewRedisProjectionCache(redisClient)
	loader := projection.NewLoader(s, cache)
	handler := command.NewHandler(s, loader)
	rates := currency.NewMemoryRateService()
	fxHandler := command.NewFXHandler(handler, rates)
	return fxHandler, rates, s, loader
}

func mustOpenAndFundFX(t *testing.T, h *command.FXHandler, ctx context.Context, id domain.AccountID, cents int64, currency domain.Currency) {
	t.Helper()
	if err := h.OpenAccount(ctx, command.OpenAccountCommand{
		AccountID: id, AccountType: domain.AssetAccount, Currency: currency,
	}); err != nil {
		t.Fatalf("open %s: %v", id, err)
	}
	if cents > 0 {
		if err := h.Deposit(ctx, command.DepositCommand{
			AccountID: id, Amount: domain.NewMoney(cents, currency),
		}); err != nil {
			t.Fatalf("fund %s: %v", id, err)
		}
	}
}

// TestFXTransfer_HappyPath is the foundational test:
// Alice sends 100 USD. Bob receives the equivalent in EUR.
// The double-entry invariant must hold per-currency.
func TestFXTransfer_HappyPath(t *testing.T) {
	h, rates, _, loader := newFXSetup(t)
	ctx := context.Background()

	rates.AddRate(domain.USD, domain.EUR, 0.92, time.Now().Add(-time.Hour)) // 1 USD = 0.92 EUR

	alice := domain.AccountID("fx-alice-" + uuid.New().String()[:6])
	bob := domain.AccountID("fx-bob-" + uuid.New().String()[:6])
	mustOpenAndFundFX(t, h, ctx, alice, 10_000, domain.USD) // Alice: $100.00 USD
	mustOpenAndFundFX(t, h, ctx, bob, 0, domain.EUR)        // Bob: €0.00 EUR

	err := h.FXTransfer(ctx, command.FXTransferCommand{
		IdempotencyKey: uuid.New().String(),
		FromAccountID:  alice,
		ToAccountID:    bob,
		Amount:         domain.NewMoney(10_000, domain.USD), // Send $100 USD
		TargetCurrency: domain.EUR,
		Description:    "international wire",
	})
	if err != nil {
		t.Fatalf("FXTransfer: %v", err)
	}

	aliceState, _ := loader.Load(ctx, alice)
	bobState, _ := loader.Load(ctx, bob)

	// Alice sent $100 USD → balance should be $0.
	if aliceState.Balance.Amount != 0 {
		t.Errorf("Alice USD balance: got %d, want 0", aliceState.Balance.Amount)
	}

	// Bob received 10000 × 0.92 = 9200 EUR cents = €92.00.
	if bobState.Balance.Amount != 9200 {
		t.Errorf("Bob EUR balance: got %d, want 9200", bobState.Balance.Amount)
	}
}

// TestFXTransfer_DoubleEntryInvariant explicitly verifies that each currency's
// postings sum to zero in the 4-leg transaction.
// This is the mathematical proof that our FX clearing pattern is correct.
func TestFXTransfer_DoubleEntryInvariant(t *testing.T) {
	h, rates, s, _ := newFXSetup(t)
	ctx := context.Background()

	rates.AddRate(domain.USD, domain.EUR, 0.85, time.Now().Add(-time.Hour))

	alice := domain.AccountID("inv-alice-" + uuid.New().String()[:6])
	bob := domain.AccountID("inv-bob-" + uuid.New().String()[:6])
	mustOpenAndFundFX(t, h, ctx, alice, 5_000, domain.USD)
	mustOpenAndFundFX(t, h, ctx, bob, 0, domain.EUR)

	h.FXTransfer(ctx, command.FXTransferCommand{
		FromAccountID:  alice,
		ToAccountID:    bob,
		Amount:         domain.NewMoney(5_000, domain.USD),
		TargetCurrency: domain.EUR,
	})

	// Find the TransactionCommitted event for alice and extract the entries.
	events, _ := s.Load(ctx, alice)
	var txnEntries []domain.Entry
	for _, e := range events {
		if tc, ok := e.(*domain.TransactionCommitted); ok {
			txnEntries = tc.Entries
			break
		}
	}
	if txnEntries == nil {
		t.Fatal("no TransactionCommitted event found")
	}

	// Validate the 4-leg transaction directly — must not return an error.
	txn := domain.Transaction{
		ID:      domain.TransactionID("test"),
		Entries: txnEntries,
	}
	if err := txn.Validate(); err != nil {
		t.Errorf("FX 4-leg transaction failed Validate(): %v", err)
	}

	// Manually verify: USD debits == USD credits, EUR debits == EUR credits.
	usdDebits, usdCredits := int64(0), int64(0)
	eurDebits, eurCredits := int64(0), int64(0)
	for _, entry := range txnEntries {
		switch entry.Amount.Currency {
		case domain.USD:
			if entry.EntryType == domain.Debit {
				usdDebits += entry.Amount.Amount
			} else {
				usdCredits += entry.Amount.Amount
			}
		case domain.EUR:
			if entry.EntryType == domain.Debit {
				eurDebits += entry.Amount.Amount
			} else {
				eurCredits += entry.Amount.Amount
			}
		}
	}

	if usdDebits != usdCredits {
		t.Errorf("USD not balanced: debits=%d credits=%d", usdDebits, usdCredits)
	}
	if eurDebits != eurCredits {
		t.Errorf("EUR not balanced: debits=%d credits=%d", eurDebits, eurCredits)
	}
}

// TestFXTransfer_InsufficientFunds verifies that the FX transfer correctly
// rejects when the source doesn't have enough funds.
func TestFXTransfer_InsufficientFunds(t *testing.T) {
	h, rates, _, _ := newFXSetup(t)
	ctx := context.Background()

	rates.AddRate(domain.USD, domain.EUR, 0.92, time.Now().Add(-time.Hour))

	alice := domain.AccountID("fx-poor-" + uuid.New().String()[:6])
	bob := domain.AccountID("fx-rich-" + uuid.New().String()[:6])
	mustOpenAndFundFX(t, h, ctx, alice, 500, domain.USD) // Only $5
	mustOpenAndFundFX(t, h, ctx, bob, 0, domain.EUR)

	err := h.FXTransfer(ctx, command.FXTransferCommand{
		FromAccountID:  alice,
		ToAccountID:    bob,
		Amount:         domain.NewMoney(10_000, domain.USD), // Try to send $100
		TargetCurrency: domain.EUR,
	})

	if err == nil {
		t.Error("expected INSUFFICIENT_FUNDS error, got nil")
	}
}

// TestFXTransfer_NoRate verifies that the transfer fails cleanly when no
// exchange rate is available for the requested currency pair.
func TestFXTransfer_NoRate(t *testing.T) {
	h, _, _, _ := newFXSetup(t)
	// No rates seeded!
	ctx := context.Background()

	alice := domain.AccountID("fx-norate-" + uuid.New().String()[:6])
	bob := domain.AccountID("fx-norate-dst-" + uuid.New().String()[:6])
	mustOpenAndFundFX(t, h, ctx, alice, 10_000, domain.USD)
	mustOpenAndFundFX(t, h, ctx, bob, 0, domain.EUR)

	err := h.FXTransfer(ctx, command.FXTransferCommand{
		FromAccountID:  alice,
		ToAccountID:    bob,
		Amount:         domain.NewMoney(10_000, domain.USD),
		TargetCurrency: domain.EUR,
	})

	if err == nil {
		t.Error("expected error for missing exchange rate, got nil")
	}
}
