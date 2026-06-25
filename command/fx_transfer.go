package command

import (
	"context"
	"errors"
	"fmt"
	"ledger/currency"
	"ledger/domain"
	"ledger/store"
	"time"
)

// FXTransferCommand is the cross-currency transfer command.
// Extends TransferCommand with a target currency, enabling the 4-leg FX clearing pattern.
type FXTransferCommand struct {
	IdempotencyKey string
	FromAccountID  domain.AccountID
	ToAccountID    domain.AccountID
	Amount         domain.Money    // The amount to debit from the source (in source currency).
	TargetCurrency domain.Currency // The currency the destination account holds.
	Description    string
}

// FXHandler extends Handler with cross-currency transfer capability.
// It embeds *Handler so all existing commands (Deposit, Withdraw, Transfer) are inherited.
type FXHandler struct {
	*Handler
	fx currency.ExchangeRateService
}

// NewFXHandler creates an FXHandler that can execute both same-currency and cross-currency transfers.
func NewFXHandler(h *Handler, fx currency.ExchangeRateService) *FXHandler {
	return &FXHandler{Handler: h, fx: fx}
}

// FX exposes the exchange rate service so the API layer can convert amounts for deposits/withdrawals.
func (h *FXHandler) FX() currency.ExchangeRateService {
	return h.fx
}

// FXTransfer executes a cross-currency transfer using the 4-leg FX clearing pattern.
//
// THE 4 LEGS (preserving the double-entry invariant across currencies):
//
//	Leg 1: Debit  Source Account       (100 USD) — source balance decreases
//	Leg 2: Credit FX Clearing (USD)    (100 USD) — USD clearing account absorbs
//	Leg 3: Debit  FX Clearing (EUR)    (95 EUR)  — EUR clearing account releases
//	Leg 4: Credit Destination Account  (95 EUR)  — destination balance increases
//
// USD postings: Debit 100, Credit 100 → sum = ZERO ✓
// EUR postings: Debit  95, Credit  95 → sum = ZERO ✓
//
// The exchange rate used is locked in at the moment of the transfer and stored in the event description for a permanent, auditable record.
func (h *FXHandler) FXTransfer(ctx context.Context, cmd FXTransferCommand) error {
	if cmd.FromAccountID == cmd.ToAccountID {
		return fmt.Errorf("transfer source and destination must be different accounts")
	}
	if !cmd.Amount.IsPositive() {
		return fmt.Errorf("transfer amount must be positive")
	}

	now := time.Now().UTC()

	// 1. Look up the locked-in exchange rate.
	converted, rate, err := h.fx.Convert(ctx, cmd.Amount, cmd.TargetCurrency, now)
	if err != nil {
		return fmt.Errorf("FX conversion %s→%s: %w", cmd.Amount.Currency, cmd.TargetCurrency, err)
	}

	// OCC retry loop — same pattern as Transfer.
	for attempt := 0; attempt < maxRetries; attempt++ {
		err = h.attemptFXTransfer(ctx, cmd, converted, rate, now)
		if err == nil {
			return nil
		}
		if !errors.Is(err, store.ErrConcurrencyConflict) {
			return err
		}
		h.loader.Invalidate(cmd.FromAccountID)
		h.loader.Invalidate(cmd.ToAccountID)
	}

	return fmt.Errorf("%w: FX transfer after %d attempts %s→%s",
		ErrTemporaryConflict, maxRetries, cmd.FromAccountID, cmd.ToAccountID)
}

func (h *FXHandler) attemptFXTransfer(
	ctx context.Context,
	cmd FXTransferCommand,
	converted domain.Money,
	rate currency.Rate,
	now time.Time,
) error {
	// Load both account states.
	fromState, err := h.loader.Load(ctx, cmd.FromAccountID)
	if err != nil {
		return fmt.Errorf("load source: %w", err)
	}
	toState, err := h.loader.Load(ctx, cmd.ToAccountID)
	if err != nil {
		return fmt.Errorf("load destination: %w", err)
	}

	// Validate.
	if !fromState.IsOpen {
		return fmt.Errorf("%w: source %s", ErrAccountClosed, cmd.FromAccountID)
	}
	if !toState.IsOpen {
		return fmt.Errorf("%w: destination %s", ErrAccountClosed, cmd.ToAccountID)
	}
	if fromState.Currency != cmd.Amount.Currency {
		return fmt.Errorf("%w: source account is %s, transfer is %s",
			ErrCurrencyMismatch, fromState.Currency, cmd.Amount.Currency)
	}
	if toState.Currency != cmd.TargetCurrency {
		return fmt.Errorf("%w: destination account is %s, target currency is %s",
			ErrCurrencyMismatch, toState.Currency, cmd.TargetCurrency)
	}
	if !fromState.AllowsOverdraft {
		if after, err := fromState.Balance.Subtract(cmd.Amount); err != nil || after.IsNegative() {
			return fmt.Errorf("%w: source balance=%s, transfer=%s",
				ErrInsufficientFunds, fromState.Balance, cmd.Amount)
		}
	}

	txnID := domain.TransactionID(cmd.IdempotencyKey)
	desc := fmt.Sprintf("%s | FX %s→%s @ %.6f | %s",
		cmd.Description, cmd.Amount.Currency, cmd.TargetCurrency, rate.Rate, string(txnID))

	// Build the 4 accounting entries.
	srcDecrease, _ := entryTypesToDecrease(fromState.AccountType)
	dstIncrease, _ := entryTypesToIncrease(toState.AccountType)

	entries := []domain.Entry{
		// Leg 1: The source account pays out. For an Asset, paying out = Credit.
		{AccountID: cmd.FromAccountID, EntryType: srcDecrease, Amount: cmd.Amount},
		// Leg 2: The USD clearing account RECEIVES USD — Asset account increases = Debit.
		{AccountID: currency.FXClearingAccountID(cmd.Amount.Currency), EntryType: domain.Debit, Amount: cmd.Amount},
		// Leg 3: The EUR clearing account RELEASES EUR — Asset account decreases = Credit.
		{AccountID: currency.FXClearingAccountID(cmd.TargetCurrency), EntryType: domain.Credit, Amount: converted},
		// Leg 4: The destination account receives EUR. For an Asset, receiving = Debit = dstIncrease.
		{AccountID: cmd.ToAccountID, EntryType: dstIncrease, Amount: converted},
	}

	txn := domain.Transaction{ID: txnID, Entries: entries, Description: desc}

	if err := txn.Validate(); err != nil {
		return fmt.Errorf("FX transaction invalid (bug): %w", err)
	}

	// Build events for both account streams.
	fromEvent := &domain.TransactionCommitted{
		BaseEvent:     domain.BaseEvent{ID: domain.EventID(cmd.IdempotencyKey + "-from"), AccID: cmd.FromAccountID, Timestamp: now, SeqNum: fromState.LastSequenceNumber + 1},
		TransactionID: txnID, Entries: entries, Description: desc,
	}
	toEvent := &domain.TransactionCommitted{
		BaseEvent:     domain.BaseEvent{ID: domain.EventID(cmd.IdempotencyKey + "-to"), AccID: cmd.ToAccountID, Timestamp: now, SeqNum: toState.LastSequenceNumber + 1},
		TransactionID: txnID, Entries: entries, Description: desc,
	}

	// Atomic two-stream append — same as Phase 5.
	if err := h.store.AppendMultiStream(
		ctx,
		cmd.FromAccountID, fromState.LastSequenceNumber, []domain.Event{fromEvent},
		cmd.ToAccountID, toState.LastSequenceNumber, []domain.Event{toEvent},
	); err != nil {
		return err
	}

	h.loader.Invalidate(cmd.FromAccountID)
	h.loader.Invalidate(cmd.ToAccountID)
	return nil
}
