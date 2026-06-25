// Package api implements the HTTP handlers for the ledger REST API.
// All endpoints are under /v1/ to support future versioning.
//
// DEPENDENCY RULE: api imports command and projection. Never domain directly for business logic.
package api

import (
	"errors"
	"fmt"
	"ledger/command"
	"ledger/domain"
	"ledger/projection"
	"ledger/store"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Server holds the dependencies injected into all HTTP handlers.
type Server struct {
	handler *command.FXHandler
	loader  projection.StateLoader
	store   store.EventStore
}

// NewServer creates the HTTP server with all dependencies wired in.
func NewServer(h *command.FXHandler, l projection.StateLoader, s store.EventStore) *Server {
	return &Server{handler: h, loader: l, store: s}

}

// ─── POST /v1/accounts ────────────────────────────────────────────────────────

// HandleOpenAccount opens a new ledger account.
// The caller supplies the account_id (a UUID they generate) so the operation is idempotent on their side.
func (s *Server) HandleOpenAccount(w http.ResponseWriter, r *http.Request) {
	var req OpenAccountRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if strings.TrimSpace(req.AccountID) == "" {
		writeError(w, http.StatusBadRequest, "MISSING_FIELD", "account_id is required")
		return
	}
	currency, ok := parseCurrency(req.Currency)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_CURRENCY",
			fmt.Sprintf("unsupported currency %q — use USD, INR, EUR, or GBP", req.Currency))
		return
	}
	accountType, ok := parseAccountType(req.AccountType)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_ACCOUNT_TYPE",
			fmt.Sprintf("unsupported account type %q — use ASSET, LIABILITY, EQUITY, REVENUE, or EXPENSE", req.AccountType))
		return
	}

	err := s.handler.OpenAccount(r.Context(), command.OpenAccountCommand{
		AccountID:       domain.AccountID(req.AccountID),
		AccountType:     accountType,
		Currency:        currency,
		AllowsOverdraft: req.AllowsOverdraft,
		OwnerName:       req.OwnerName,
	})
	if err != nil {
		translateError(w, err)
		return
	}

	writeJSON(w, http.StatusCreated, OpenAccountResponse{AccountID: req.AccountID})
}

// ─── POST /v1/accounts/{id}/deposits ──────────────────────────────────────────

func (s *Server) HandleDeposit(w http.ResponseWriter, r *http.Request) {
	accountID := extractAccountID(r)
	var req DepositRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	incomingCurrency, ok := parseCurrency(req.Currency)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_CURRENCY", "unsupported currency: "+req.Currency)
		return
	}
	if req.AmountMinorUnits <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_AMOUNT", "amount_minor_units must be positive")
		return
	}

	// Load the account to discover its native currency.
	acctState, err := s.loader.Load(r.Context(), domain.AccountID(accountID))
	if err != nil {
		translateError(w, err)
		return
	}

	amountToDeposit := domain.NewMoney(req.AmountMinorUnits, incomingCurrency)

	// If the deposit currency differs from the account's native currency, convert it.
	if incomingCurrency != acctState.Currency {
		converted, _, err := s.handler.FX().Convert(r.Context(), amountToDeposit, acctState.Currency, time.Now().UTC())
		if err != nil {
			writeError(w, http.StatusBadGateway, "FX_ERROR", fmt.Sprintf("FX conversion %s→%s failed: %v", incomingCurrency, acctState.Currency, err))
			return
		}
		amountToDeposit = converted
	}

	if err := s.handler.Deposit(r.Context(), command.DepositCommand{
		AccountID: domain.AccountID(accountID),
		Amount:    amountToDeposit,
	}); err != nil {
		translateError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"message": "deposit successful"})
}

// ─── POST /v1/accounts/{id}/withdrawals ───────────────────────────────────────

func (s *Server) HandleWithdraw(w http.ResponseWriter, r *http.Request) {
	accountID := extractAccountID(r)
	var req WithdrawRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	incomingCurrency, ok := parseCurrency(req.Currency)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_CURRENCY", "unsupported currency: "+req.Currency)
		return
	}
	if req.AmountMinorUnits <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_AMOUNT", "amount_minor_units must be positive")
		return
	}

	// Load the account to discover its native currency.
	acctState, err := s.loader.Load(r.Context(), domain.AccountID(accountID))
	if err != nil {
		translateError(w, err)
		return
	}

	amountToWithdraw := domain.NewMoney(req.AmountMinorUnits, incomingCurrency)

	// If the withdrawal currency differs from the account's native currency, convert it.
	if incomingCurrency != acctState.Currency {
		converted, _, err := s.handler.FX().Convert(r.Context(), amountToWithdraw, acctState.Currency, time.Now().UTC())
		if err != nil {
			writeError(w, http.StatusBadGateway, "FX_ERROR", fmt.Sprintf("FX conversion %s→%s failed: %v", incomingCurrency, acctState.Currency, err))
			return
		}
		amountToWithdraw = converted
	}

	if err := s.handler.Withdraw(r.Context(), command.WithdrawCommand{
		AccountID: domain.AccountID(accountID),
		Amount:    amountToWithdraw,
	}); err != nil {
		translateError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]string{"message": "withdrawal successful"})
}

// ─── POST /v1/transfers ───────────────────────────────────────────────────────

func (s *Server) HandleTransfer(w http.ResponseWriter, r *http.Request) {
	var req TransferRequest
	if !decodeJSON(w, r, &req) {
		return
	}

	if req.IdempotencyKey == "" {
		req.IdempotencyKey = uuid.New().String() // generate one if caller didn't supply
	}
	if req.FromAccountID == "" || req.ToAccountID == "" {
		writeError(w, http.StatusBadRequest, "MISSING_FIELD", "from_account_id and to_account_id are required")
		return
	}
	currency, ok := parseCurrency(req.Currency)
	if !ok {
		writeError(w, http.StatusBadRequest, "INVALID_CURRENCY", "unsupported currency: "+req.Currency)
		return
	}
	if req.AmountMinorUnits <= 0 {
		writeError(w, http.StatusBadRequest, "INVALID_AMOUNT", "amount_minor_units must be positive")
		return
	}

	// Automatically determine the target currency by looking up the destination account
	toState, err := s.loader.Load(r.Context(), domain.AccountID(req.ToAccountID))
	if err != nil {
		translateError(w, err)
		return
	}

	if toState.Currency != currency {
		err = s.handler.FXTransfer(r.Context(), command.FXTransferCommand{
			IdempotencyKey: req.IdempotencyKey,
			FromAccountID:  domain.AccountID(req.FromAccountID),
			ToAccountID:    domain.AccountID(req.ToAccountID),
			Amount:         domain.NewMoney(req.AmountMinorUnits, currency),
			TargetCurrency: toState.Currency,
			Description:    req.Description,
		})
	} else {
		err = s.handler.Transfer(r.Context(), command.TransferCommand{
			IdempotencyKey: req.IdempotencyKey,
			FromAccountID:  domain.AccountID(req.FromAccountID),
			ToAccountID:    domain.AccountID(req.ToAccountID),
			Amount:         domain.NewMoney(req.AmountMinorUnits, currency),
			Description:    req.Description,
		})
	}

	if err != nil {
		translateError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, TransferResponse{Message: "transfer successful"})
}

// ─── GET /v1/accounts/{id}/balance ───────────────────────────────────────────

// HandleBalance returns the current (or point-in-time) balance for an account.
// Supports ?as_of=2025-06-01T00:00:00.000000000Z for historical queries.
func (s *Server) HandleBalance(w http.ResponseWriter, r *http.Request) {
	accountID := extractAccountID(r)

	var state projection.AccountState
	var err error

	if asOfStr := r.URL.Query().Get("as_of"); asOfStr != "" {
		// Try nanosecond precision first, fall back to second precision.
		asOf, parseErr := time.Parse(time.RFC3339Nano, asOfStr)
		if parseErr != nil {
			asOf, parseErr = time.Parse(time.RFC3339, asOfStr)
		}
		if parseErr != nil {
			writeError(w, http.StatusBadRequest, "INVALID_TIMESTAMP",
				"as_of must be RFC 3339 e.g. 2025-01-15T00:00:00Z or 2025-01-15T00:00:00.000000000Z")
			return
		}
		state, err = s.loader.LoadAsOf(r.Context(), domain.AccountID(accountID), asOf)
	} else {
		state, err = s.loader.Load(r.Context(), domain.AccountID(accountID))
	}

	if err != nil {
		translateError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, BalanceResponse{
		AccountID:          accountID,
		BalanceMinorUnits:  state.Balance.Amount,
		Currency:           string(state.Currency),
		IsOpen:             state.IsOpen,
		LastSequenceNumber: state.LastSequenceNumber,
	})
}


// ─── GET /v1/accounts/{id}/audit ──────────────────────────────────────────────

// HandleAudit returns the full, ordered audit trail for an account.
// Each line shows the event, the amount, the entry type, and the running balance after that event.
// Supports ?from=...&to=... for time-bounded queries.
//
// This is the endpoint that makes event sourcing shine: the entire history is
// reconstructable at any time, with running balances, from the raw event log.
func (s *Server) HandleAudit(w http.ResponseWriter, r *http.Request) {
	accountID := extractAccountID(r)
	ctx := r.Context()

	// Optional time-range filters.
	var (
		from time.Time
		to   = time.Now().UTC().Add(time.Second) // default: up to now (inclusive)
	)

	if fromStr := r.URL.Query().Get("from"); fromStr != "" {
		t, err := time.Parse(time.RFC3339, fromStr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_TIMESTAMP", "from must be RFC 3339")
			return
		}
		from = t
	}
	if toStr := r.URL.Query().Get("to"); toStr != "" {
		t, err := time.Parse(time.RFC3339, toStr)
		if err != nil {
			writeError(w, http.StatusBadRequest, "INVALID_TIMESTAMP", "to must be RFC 3339")
			return
		}
		to = t
	}

	// Load the full event stream (or up to `to` if specified).
	events, err := s.store.LoadUpTo(ctx, domain.AccountID(accountID), to)
	if err != nil {
		translateError(w, err)
		return
	}

	// Build the audit trail (running balance fold).
	lines, err := projection.BuildAuditTrail(events)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "PROJECTION_ERROR", err.Error())
		return
	}

	// Convert to API response shape and apply the optional `from` filter.
	entries := make([]AuditEntry, 0, len(lines))
	var currency string
	var currentBalance int64

	for _, line := range lines {
		currency = line.Currency
		currentBalance = line.RunningBalance

		// Apply from-filter: skip entries before the requested start time.
		if !from.IsZero() && line.OccurredAt < from.Format(time.RFC3339) {
			continue
		}

		entries = append(entries, AuditEntry{
			SequenceNumber:   line.SequenceNumber,
			OccurredAt:       line.OccurredAt,
			EventType:        line.EventType,
			Description:      line.Description,
			AmountMinorUnits: line.AmountMinorUnits,
			EntryType:        line.EntryType,
			RunningBalance:   line.RunningBalance,
			Currency:         line.Currency,
		})
	}

	writeJSON(w, http.StatusOK, AuditResponse{
		AccountID:      accountID,
		Entries:        entries,
		CurrentBalance: currentBalance,
		Currency:       currency,
	})
}

// ─── Error Translation ────────────────────────────────────────────────────────

// translateError maps domain/command errors to HTTP status codes.
// This is the ONLY place where Go errors become HTTP status codes.
// Callers never see raw pq errors, EOF errors, or Go runtime errors.
func translateError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, command.ErrAccountClosed):
		writeError(w, http.StatusConflict, "ACCOUNT_CLOSED", err.Error())
	case errors.Is(err, command.ErrInsufficientFunds):
		writeError(w, http.StatusUnprocessableEntity, "INSUFFICIENT_FUNDS", err.Error())
	case errors.Is(err, command.ErrCurrencyMismatch):
		writeError(w, http.StatusBadRequest, "CURRENCY_MISMATCH", err.Error())
	case errors.Is(err, command.ErrTemporaryConflict):
		writeError(w, http.StatusConflict, "TEMPORARY_CONFLICT", "too many concurrent modifications — please retry")
	case errors.Is(err, store.ErrConcurrencyConflict):
		writeError(w, http.StatusConflict, "CONCURRENCY_CONFLICT", "concurrent modification — please retry")
	default:
		writeError(w, http.StatusInternalServerError, "INTERNAL_ERROR", "an unexpected error occurred")
	}
}

// ─── URL Path Helpers ─────────────────────────────────────────────────────────

// extractAccountID pulls the account ID segment from the URL path.
// For /v1/accounts/abc-123/balance it returns "abc-123".
// Uses stdlib path parsing — no external router needed.
func extractAccountID(r *http.Request) string {
	// Path: /v1/accounts/{id}/... — the ID is the 4th segment (index 3).
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) >= 3 {
		return parts[2] // v1 / accounts / {id}
	}
	return ""
}
