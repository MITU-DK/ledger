// Package command implements the write side of the event-sourced ledger.
//
// DEPENDENCY RULE: command imports domain, store, projection. Never api.
//
// WRITE FLOW: Validate → Load state → Check invariants → Build event → Append (OCC retry)
package command

import (
	"context"
	"errors"
	"fmt"
	"ledger/domain"
	"ledger/projection"
	"ledger/store"
	"time"

	"github.com/google/uuid"
)

const maxRetries = 3

// Handler is the only thing allowed to call EventStore.Append().
type Handler struct {
	store  store.EventStore
	loader projection.StateLoader
}

// Deposit increases an account's balance from an external source.
func (h *Handler) Deposit(ctx context.Context, cmd DepositCommand) error {
	return h.retryOnConflict(ctx, cmd.AccountID,
		func(s projection.AccountState) ([]domain.Event, error) {
			if !s.IsOpen {
				return nil, ErrAccountClosed
			}
			if s.Currency != cmd.Amount.Currency {
				return nil, fmt.Errorf("%w: account=%s amount=%s", ErrCurrencyMismatch, s.Currency, cmd.Amount.Currency)
			}
			if !cmd.Amount.IsPositive() {
				return nil, fmt.Errorf("deposit amount must be positive")
			}
			credit, debit := entryTypesToIncrease(s.AccountType)
			return buildEvent(cmd.AccountID, s.LastSequenceNumber, "deposit", []domain.Entry{
				{AccountID: cmd.AccountID, EntryType: credit, Amount: cmd.Amount},
				{AccountID: "external-inflow", EntryType: debit, Amount: cmd.Amount},
			})
		})
}

// Withdraw decreases an account's balance to an external destination.
func (h *Handler) Withdraw(ctx context.Context, cmd WithdrawCommand) error {
	return h.retryOnConflict(ctx, cmd.AccountID,
		func(s projection.AccountState) ([]domain.Event, error) {
			if !s.IsOpen {
				return nil, ErrAccountClosed
			}
			if s.Currency != cmd.Amount.Currency {
				return nil, fmt.Errorf("%w: account=%s amount=%s", ErrCurrencyMismatch, s.Currency, cmd.Amount.Currency)
			}
			if !cmd.Amount.IsPositive() {
				return nil, fmt.Errorf("withdrawal amount must be positive")
			}
			if !s.AllowsOverdraft {
				if after, err := s.Balance.Subtract(cmd.Amount); err != nil || after.IsNegative() {
					return nil, fmt.Errorf("%w: balance=%s withdrawal=%s", ErrInsufficientFunds, s.Balance, cmd.Amount)
				}
			}
			debit, credit := entryTypesToDecrease(s.AccountType)
			return buildEvent(cmd.AccountID, s.LastSequenceNumber, "withdrawal",
				[]domain.Entry{
					{AccountID: cmd.AccountID, EntryType: debit, Amount: cmd.Amount},
					{AccountID: "external-outflow", EntryType: credit, Amount: cmd.Amount},
				})
		})
}

func entryTypesToIncrease(t domain.AccountType) (target, contra domain.EntryType) {
	if t == domain.AssetAccount || t == domain.ExpenseAccount {
		return domain.Debit, domain.Credit
	}
	return domain.Credit, domain.Debit
}
func entryTypesToDecrease(t domain.AccountType) (target, contra domain.EntryType) {
	target, contra = entryTypesToIncrease(t) // just flip them
	return contra, target
}

// buildEvent assembles a validated TransactionCommitted event ready to append.
func buildEvent(accountID domain.AccountID, lastSeq int64, desc string, entries []domain.Entry) ([]domain.Event, error) {

	txn := domain.Transaction{ID: domain.TransactionID(uuid.New().String()), Entries: entries, Description: desc}

	if err := txn.Validate(); err != nil {
		return nil, fmt.Errorf("transaction invalid: %w", err)
	}
	return []domain.Event{&domain.TransactionCommitted{
		BaseEvent:     domain.BaseEvent{ID: domain.EventID(uuid.New().String()), AccID: accountID, Timestamp: time.Now().UTC(), SeqNum: lastSeq + 1},
		TransactionID: txn.ID,
		Entries:       txn.Entries,
		Description:   txn.Description,
	}}, nil
}

// retryOnConflict runs buildEvents, appends the result, and retries on OCC conflict up to maxRetries times.
func (h *Handler) retryOnConflict(ctx context.Context, accountID domain.AccountID, buildEventssss func(projection.AccountState) ([]domain.Event, error)) error {

	for range maxRetries {
		state, err := h.loader.Load(ctx, accountID)
		if err != nil {
			return fmt.Errorf("load account %s: %w", accountID, err)
		}
		events, err := buildEventssss(state)
		if err != nil {
			return err // business rule — do not retry
		}
		err = h.store.Append(ctx, accountID, state.LastSequenceNumber, events)
		if err == nil {
			h.loader.Invalidate(accountID)
			return nil
		}
		if !errors.Is(err, store.ErrConcurrencyConflict) {
			return fmt.Errorf("append events: %w", err)
		}
		h.loader.Invalidate(accountID)
	}
	return fmt.Errorf("%w: after %d attempts for account %s", ErrTemporaryConflict, maxRetries, accountID)
}

func NewHandler(s store.EventStore, l projection.StateLoader) *Handler {
	return &Handler{store: s, loader: l}
}
