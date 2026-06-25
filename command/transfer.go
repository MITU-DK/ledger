package command

import (
	"context"
	"errors"
	"fmt"
	"ledger/domain"
	"ledger/store"
	"time"
)

// Transfer moves money atomically between two accounts.
// Phase 5: uses AppendMultiStream so both account streams are written in ONE database transaction.
// If the process crashes mid-transfer, Postgres rolls back entirely — no money can vanish.
func (h *Handler) Transfer(ctx context.Context, cmd TransferCommand) error {
	if cmd.FromAccountID == cmd.ToAccountID {
		return fmt.Errorf("transfer source and destination must be different accounts")
	}
	if !cmd.Amount.IsPositive() {
		return fmt.Errorf("transfer amount must be positive")
	}

	// OCC retry loop — reload both account states on conflict.
	for attempt := 0; attempt < maxRetries; attempt++ {
		err := h.attemptTransfer(ctx, cmd)
		if err == nil {
			return nil // success
		}
		if !errors.Is(err, store.ErrConcurrencyConflict) {
			return err // business rule violation — don't retry
		}
		// Concurrency conflict: another writer touched one of the accounts.
		// Invalidate both caches and reload on the next iteration.
		h.loader.Invalidate(cmd.FromAccountID)
		h.loader.Invalidate(cmd.ToAccountID)
	}

	return fmt.Errorf("%w: after %d attempts for transfer %s→%s",
		ErrTemporaryConflict, maxRetries, cmd.FromAccountID, cmd.ToAccountID)
}

func (h *Handler) attemptTransfer(ctx context.Context, cmd TransferCommand) error {
	// Step 1: Load current state for both accounts.
	fromState, err := h.loader.Load(ctx, cmd.FromAccountID)
	if err != nil {
		return fmt.Errorf("load source account: %w", err)
	}
	toState, err := h.loader.Load(ctx, cmd.ToAccountID)
	if err != nil {
		return fmt.Errorf("load destination account: %w", err)
	}

	// Step 2: Validate business invariants.
	if !fromState.IsOpen {
		return fmt.Errorf("%w: source account %s", ErrAccountClosed, cmd.FromAccountID)
	}
	if !toState.IsOpen {
		return fmt.Errorf("%w: destination account %s", ErrAccountClosed, cmd.ToAccountID)
	}
	if fromState.Currency != cmd.Amount.Currency {
		return fmt.Errorf("%w: source account is %s, transfer is %s", ErrCurrencyMismatch, fromState.Currency, cmd.Amount.Currency)
	}
	if fromState.Currency != toState.Currency {
		return fmt.Errorf("%w: source is %s, destination is %s (use FX clearing for cross-currency)", ErrCurrencyMismatch, fromState.Currency, toState.Currency)
	}

	// THE MOST CRITICAL CHECK: Can the source afford this transfer?
	if !fromState.AllowsOverdraft {
		if after, err := fromState.Balance.Subtract(cmd.Amount); err != nil || after.IsNegative() {
			return fmt.Errorf("%w: source balance=%s, transfer amount=%s", ErrInsufficientFunds, fromState.Balance, cmd.Amount)
		}
	}

	// The IdempotencyKey becomes the TransactionID to prevent duplicate processing.
	txnID := domain.TransactionID(cmd.IdempotencyKey)
	now := time.Now().UTC()
	sourceEntry, _ := entryTypesToDecrease(fromState.AccountType)
	destEntry, _ := entryTypesToIncrease(toState.AccountType)

	entries := []domain.Entry{
		{AccountID: cmd.FromAccountID, EntryType: sourceEntry, Amount: cmd.Amount},
		{AccountID: cmd.ToAccountID, EntryType: destEntry, Amount: cmd.Amount},
	}

	txn := domain.Transaction{ID: txnID, Entries: entries, Description: cmd.Description}
	if err := txn.Validate(); err != nil {
		return fmt.Errorf("transfer transaction invalid (bug): %w", err)
	}

	fromEvent := &domain.TransactionCommitted{
		BaseEvent:     domain.BaseEvent{ID: domain.EventID(cmd.IdempotencyKey + "-from"), AccID: cmd.FromAccountID, Timestamp: now, SeqNum: fromState.LastSequenceNumber + 1},
		TransactionID: txnID, Entries: entries, Description: cmd.Description,
	}
	toEvent := &domain.TransactionCommitted{
		BaseEvent:     domain.BaseEvent{ID: domain.EventID(cmd.IdempotencyKey + "-to"), AccID: cmd.ToAccountID, Timestamp: now, SeqNum: toState.LastSequenceNumber + 1},
		TransactionID: txnID, Entries: entries, Description: cmd.Description,
	}

	err = h.store.AppendMultiStream(
		ctx,
		cmd.FromAccountID, fromState.LastSequenceNumber, []domain.Event{fromEvent},
		cmd.ToAccountID, toState.LastSequenceNumber, []domain.Event{toEvent},
	)

	if err != nil {
		return err // ErrConcurrencyConflict is propagated to the retry loop in Transfer()
	}

	h.loader.Invalidate(cmd.FromAccountID)
	h.loader.Invalidate(cmd.ToAccountID)
	return nil
}
