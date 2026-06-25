package projection

import (
	"fmt"
	"ledger/domain"
)

// AuditLine is one row in the audit trail response.
// It records what happened, the impact amount, and the running balance AFTER that event.
// This is computed by the projector during the fold — not stored anywhere.
type AuditLine struct {
	SequenceNumber   int64
	OccurredAt       string // RFC 3339
	EventType        string
	Description      string
	AmountMinorUnits int64
	EntryType        string // "DEBIT" | "CREDIT" | "" (for open/close events)
	RunningBalance   int64  // balance AFTER this event
	Currency         string
}

// BuildAuditTrail replays an event stream and returns a full audit trail.
// Each line shows exactly what happened and what the balance was immediately after.
// This is the function that proves the full value of event sourcing:
// the entire ledger history is reconstructable at any time from the raw event log.
func BuildAuditTrail(events []domain.Event) ([]AuditLine, error) {
	state := AccountState{}
	lines := make([]AuditLine, 0, len(events))

	for _, e := range events {
		var err error
		var line AuditLine

		switch evt := e.(type) {
		case *domain.AccountOpened:
			state.AccountID = evt.GetAccountID()
			state.AccountType = evt.AccountType
			state.Currency = evt.Currency
			state.AllowsOverdraft = evt.AllowsOverdraft
			state.IsOpen = true
			state.Balance = domain.NewMoney(0, evt.Currency)
			state.LastSequenceNumber = evt.GetSequenceNumber()

			line = AuditLine{
				SequenceNumber: evt.GetSequenceNumber(),
				OccurredAt:     evt.GetOccurredAt().Format("2006-01-02T15:04:05Z07:00"),
				EventType:      "AccountOpened",
				Description:    "Account opened",
				RunningBalance: 0,
				Currency:       string(evt.Currency),
			}

		case *domain.AccountClosed:
			state.IsOpen = false
			state.LastSequenceNumber = evt.GetSequenceNumber()

			line = AuditLine{
				SequenceNumber: evt.GetSequenceNumber(),
				OccurredAt:     evt.GetOccurredAt().Format("2006-01-02T15:04:05Z07:00"),
				EventType:      "AccountClosed",
				Description:    "Account closed",
				RunningBalance: state.Balance.Amount,
				Currency:       string(state.Currency),
			}

		case *domain.TransactionCommitted:
			// Apply ALL entries that belong to this account, accumulate the net delta.
			var netDelta int64
			var entryTypeSummary string
			var amountSummary int64

			for _, entry := range evt.Entries {
				if entry.AccountID != state.AccountID {
					continue
				}
				delta, deltaErr := balanceDelta(state.AccountType, entry.EntryType, entry.Amount)
				if deltaErr != nil {
					return nil, fmt.Errorf("audit trail: %w", deltaErr)
				}
				netDelta += delta.Amount
				entryTypeSummary = string(entry.EntryType)
				amountSummary = entry.Amount.Amount
			}

			newBalance, err2 := state.Balance.Add(domain.NewMoney(netDelta, state.Currency))
			if err2 != nil {
				return nil, fmt.Errorf("audit trail balance: %w", err2)
			}
			state.Balance = newBalance
			state.LastSequenceNumber = evt.GetSequenceNumber()

			desc := evt.Description
			if desc == "" {
				desc = string(evt.TransactionID)
			}

			line = AuditLine{
				SequenceNumber:   evt.GetSequenceNumber(),
				OccurredAt:       evt.GetOccurredAt().Format("2006-01-02T15:04:05Z07:00"),
				EventType:        "TransactionCommitted",
				Description:      desc,
				AmountMinorUnits: amountSummary,
				EntryType:        entryTypeSummary,
				RunningBalance:   state.Balance.Amount,
				Currency:         string(state.Currency),
			}

		default:
			state.LastSequenceNumber = e.GetSequenceNumber()
			continue // skip unknown events — forward compatible
		}

		if err != nil {
			return nil, err
		}
		lines = append(lines, line)
	}

	return lines, nil
}
