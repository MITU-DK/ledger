package command

import (
	"context"
	"errors"
	"fmt"
	"ledger/domain"
	"ledger/store"
	"time"

	"github.com/google/uuid"
)

// It fails if an account with the same ID already exists.
func (h *Handler) OpenAccount(ctx context.Context, cmd OpenAccountCommand) error {
	// Safety check: an account should not be opened twice.
	// We verify the stream is truly empty (expectedVersion=0).
	event := &domain.AccountOpened{
		BaseEvent: domain.BaseEvent{
			ID:        domain.EventID(uuid.New().String()),
			AccID:     cmd.AccountID,
			Timestamp: time.Now().UTC(),
			SeqNum:    1, // First event in the stream is always sequence 1.
		},
		AccountType:     cmd.AccountType,
		Currency:        cmd.Currency,
		AllowsOverdraft: cmd.AllowsOverdraft,
		OwnerName:       cmd.OwnerName,
	}

	// expectedVersion=0 means "this stream must be EMPTY".
	// If another goroutine opened the same account between our check and our write,
	// the UNIQUE(account_id, seq=1) constraint fires and we get ErrConcurrencyConflict.
	err := h.store.Append(ctx, cmd.AccountID, 0, []domain.Event{event})
	if err != nil {
		if errors.Is(err, store.ErrConcurrencyConflict) {
			return fmt.Errorf("account %s already exists", cmd.AccountID)
		}
		return fmt.Errorf("open account: %w", err)
	}

	h.loader.Invalidate(cmd.AccountID)
	return nil
}
