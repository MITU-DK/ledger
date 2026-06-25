package api_test

// Phase 6 integration tests — using httptest.NewServer, no real Postgres needed.
// Every test goes through the full HTTP stack: middleware → handler → command → store → projector.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"ledger/api"
	"ledger/command"
	"ledger/currency"
	"ledger/projection"
	"ledger/store"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

// ─── Test Fixture ─────────────────────────────────────────────────────────────

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	s := store.NewMemoryEventStore()
	redisClient := redis.NewClient(&redis.Options{Addr: "localhost:6379"})
	cache := projection.NewRedisProjectionCache(redisClient)
	loader := projection.NewLoader(s, cache)
	handler := command.NewHandler(s, loader)
	rates := currency.NewMemoryRateService()
	fxHandler := command.NewFXHandler(handler, rates)
	srv := api.NewServer(fxHandler, loader, s)
	return httptest.NewServer(srv.NewRouter())
}

func post(t *testing.T, server *httptest.Server, path string, body any) *http.Response {
	t.Helper()
	b, _ := json.Marshal(body)
	resp, err := http.Post(server.URL+path, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatalf("POST %s: %v", path, err)
	}
	return resp
}

func get(t *testing.T, server *httptest.Server, path string) *http.Response {
	t.Helper()
	resp, err := http.Get(server.URL + path)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	return resp
}

func decode(t *testing.T, resp *http.Response, v any) {
	t.Helper()
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		t.Fatalf("decode response: %v", err)
	}
}

// ─── Tests ────────────────────────────────────────────────────────────────────

func TestHealthz(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	resp := get(t, srv, "/healthz")
	if resp.StatusCode != http.StatusOK {
		t.Errorf("healthz: got %d, want 200", resp.StatusCode)
	}
}

func TestOpenAccount_HappyPath(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	resp := post(t, srv, "/v1/accounts", api.OpenAccountRequest{
		AccountID:   "test-alice-001",
		AccountType: "ASSET",
		Currency:    "USD",
		OwnerName:   "Alice",
	})

	if resp.StatusCode != http.StatusCreated {
		t.Errorf("OpenAccount: got %d, want 201", resp.StatusCode)
	}
	var body api.OpenAccountResponse
	decode(t, resp, &body)
	if body.AccountID != "test-alice-001" {
		t.Errorf("AccountID: got %q, want %q", body.AccountID, "test-alice-001")
	}
}

func TestOpenAccount_MissingAccountID(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	resp := post(t, srv, "/v1/accounts", api.OpenAccountRequest{
		AccountType: "ASSET",
		Currency:    "USD",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing account_id: got %d, want 400", resp.StatusCode)
	}
}

func TestOpenAccount_InvalidCurrency(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	resp := post(t, srv, "/v1/accounts", api.OpenAccountRequest{
		AccountID:   "acc-xyz",
		AccountType: "ASSET",
		Currency:    "MONOPOLY_MONEY",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("invalid currency: got %d, want 400", resp.StatusCode)
	}
}

func TestBalance_AfterDeposit(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	const accountID = "test-balance-001"
	post(t, srv, "/v1/accounts", api.OpenAccountRequest{
		AccountID: accountID, AccountType: "ASSET", Currency: "USD",
	})
	post(t, srv, fmt.Sprintf("/v1/accounts/%s/deposits", accountID), map[string]any{
		"amount_minor_units": 5000,
		"currency":           "USD",
	})

	resp := get(t, srv, fmt.Sprintf("/v1/accounts/%s/balance", accountID))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("balance: got %d, want 200", resp.StatusCode)
	}
	var body api.BalanceResponse
	decode(t, resp, &body)

	if body.BalanceMinorUnits != 5000 {
		t.Errorf("balance: got %d, want 5000", body.BalanceMinorUnits)
	}
	if body.Currency != "USD" {
		t.Errorf("currency: got %q, want USD", body.Currency)
	}
}

func TestBalance_PointInTime(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	const accountID = "test-pit-001"
	post(t, srv, "/v1/accounts", api.OpenAccountRequest{
		AccountID: accountID, AccountType: "ASSET", Currency: "USD",
	})
	// Record a timestamp between two deposits.
	post(t, srv, fmt.Sprintf("/v1/accounts/%s/deposits", accountID), map[string]any{
		"amount_minor_units": 3000, "currency": "USD",
	})
	checkpoint := time.Now().UTC()
	time.Sleep(5 * time.Millisecond) // ensure the second deposit is strictly after
	post(t, srv, fmt.Sprintf("/v1/accounts/%s/deposits", accountID), map[string]any{
		"amount_minor_units": 2000, "currency": "USD",
	})

	// Query at the checkpoint — should see 3000, not 5000.
	asOf := checkpoint.Format(time.RFC3339Nano)
	resp := get(t, srv, fmt.Sprintf("/v1/accounts/%s/balance?as_of=%s", accountID, asOf))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("point-in-time: got %d, want 200", resp.StatusCode)
	}
	var body api.BalanceResponse
	decode(t, resp, &body)
	if body.BalanceMinorUnits != 3000 {
		t.Errorf("point-in-time balance: got %d, want 3000", body.BalanceMinorUnits)
	}
}

func TestTransfer_HappyPath(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	post(t, srv, "/v1/accounts", api.OpenAccountRequest{AccountID: "src", AccountType: "ASSET", Currency: "USD"})
	post(t, srv, "/v1/accounts", api.OpenAccountRequest{AccountID: "dst", AccountType: "ASSET", Currency: "USD"})
	post(t, srv, "/v1/accounts/src/deposits", map[string]any{"amount_minor_units": 10000, "currency": "USD"})

	resp := post(t, srv, "/v1/transfers", api.TransferRequest{
		IdempotencyKey:   "idem-001",
		FromAccountID:    "src",
		ToAccountID:      "dst",
		AmountMinorUnits: 4000,
		Currency:         "USD",
		Description:      "test transfer",
	})
	if resp.StatusCode != http.StatusOK {
		var errBody api.ErrorResponse
		decode(t, resp, &errBody)
		t.Fatalf("transfer: got %d — %s: %s", resp.StatusCode, errBody.Code, errBody.Message)
	}

	// Verify conservation: src=6000, dst=4000.
	var srcBal, dstBal api.BalanceResponse
	decode(t, get(t, srv, "/v1/accounts/src/balance"), &srcBal)
	decode(t, get(t, srv, "/v1/accounts/dst/balance"), &dstBal)

	if srcBal.BalanceMinorUnits != 6000 {
		t.Errorf("src balance: got %d, want 6000", srcBal.BalanceMinorUnits)
	}
	if dstBal.BalanceMinorUnits != 4000 {
		t.Errorf("dst balance: got %d, want 4000", dstBal.BalanceMinorUnits)
	}
}

func TestTransfer_InsufficientFunds(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	post(t, srv, "/v1/accounts", api.OpenAccountRequest{AccountID: "poor-src", AccountType: "ASSET", Currency: "USD"})
	post(t, srv, "/v1/accounts", api.OpenAccountRequest{AccountID: "rich-dst", AccountType: "ASSET", Currency: "USD"})
	post(t, srv, "/v1/accounts/poor-src/deposits", map[string]any{"amount_minor_units": 100, "currency": "USD"})

	resp := post(t, srv, "/v1/transfers", api.TransferRequest{
		FromAccountID:    "poor-src",
		ToAccountID:      "rich-dst",
		AmountMinorUnits: 9999,
		Currency:         "USD",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("insufficient funds: got %d, want 422", resp.StatusCode)
	}
	var errBody api.ErrorResponse
	decode(t, resp, &errBody)
	if errBody.Code != "INSUFFICIENT_FUNDS" {
		t.Errorf("error code: got %q, want INSUFFICIENT_FUNDS", errBody.Code)
	}
}

func TestAuditTrail_Structure(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	const accountID = "test-audit-001"
	post(t, srv, "/v1/accounts", api.OpenAccountRequest{AccountID: accountID, AccountType: "ASSET", Currency: "USD"})
	post(t, srv, fmt.Sprintf("/v1/accounts/%s/deposits", accountID), map[string]any{"amount_minor_units": 5000, "currency": "USD"})
	post(t, srv, fmt.Sprintf("/v1/accounts/%s/withdrawals", accountID), map[string]any{"amount_minor_units": 1500, "currency": "USD"})

	resp := get(t, srv, fmt.Sprintf("/v1/accounts/%s/audit", accountID))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("audit: got %d, want 200", resp.StatusCode)
	}
	var body api.AuditResponse
	decode(t, resp, &body)

	// 3 events: AccountOpened, TransactionCommitted (deposit), TransactionCommitted (withdraw).
	if len(body.Entries) != 3 {
		t.Errorf("audit entries: got %d, want 3", len(body.Entries))
	}
	// Final balance: 5000 - 1500 = 3500
	if body.CurrentBalance != 3500 {
		t.Errorf("current balance: got %d, want 3500", body.CurrentBalance)
	}
	// Running balance on the last entry must match the final balance.
	last := body.Entries[len(body.Entries)-1]
	if last.RunningBalance != 3500 {
		t.Errorf("last running balance: got %d, want 3500", last.RunningBalance)
	}
	// The withdrawal entry should show a debit (asset decreases on credit).
	if last.EntryType == "" {
		t.Error("last entry type should not be empty")
	}
}

func TestAuditTrail_EmptyAccount(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	const accountID = "test-audit-empty"
	post(t, srv, "/v1/accounts", api.OpenAccountRequest{AccountID: accountID, AccountType: "ASSET", Currency: "USD"})

	resp := get(t, srv, fmt.Sprintf("/v1/accounts/%s/audit", accountID))
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("audit empty: got %d, want 200", resp.StatusCode)
	}
	var body api.AuditResponse
	decode(t, resp, &body)
	// Just the AccountOpened entry.
	if len(body.Entries) != 1 {
		t.Errorf("audit entries for new account: got %d, want 1", len(body.Entries))
	}
}

func TestTransfer_InvalidIdempotencyKey_MissingFromTo(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	resp := post(t, srv, "/v1/transfers", api.TransferRequest{
		AmountMinorUnits: 1000,
		Currency:         "USD",
	})
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("missing from/to: got %d, want 400", resp.StatusCode)
	}
}

func TestWithdraw_InsufficientFunds(t *testing.T) {
	srv := newTestServer(t)
	defer srv.Close()

	post(t, srv, "/v1/accounts", api.OpenAccountRequest{AccountID: "broke", AccountType: "ASSET", Currency: "USD"})
	post(t, srv, "/v1/accounts/broke/deposits", map[string]any{"amount_minor_units": 100, "currency": "USD"})

	resp := post(t, srv, "/v1/accounts/broke/withdrawals", map[string]any{
		"amount_minor_units": 9999,
		"currency":           "USD",
	})
	if resp.StatusCode != http.StatusUnprocessableEntity {
		t.Errorf("overdraft: got %d, want 422", resp.StatusCode)
	}
}
