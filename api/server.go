package api

import (
	"net/http"
	"time"
)

// NewRouter wires all routes and applies the middleware stack.
//
//	POST   /v1/accounts                      — open a new account
//	GET    /v1/accounts/{id}/balance         — current balance (or ?as_of=RFC3339 for point-in-time)
//	GET    /v1/accounts/{id}/audit           — full audit trail (?from=...&to=... optional)
//	POST   /v1/accounts/{id}/deposits        — deposit money
//	POST   /v1/accounts/{id}/withdrawals     — withdraw money
//	POST   /v1/transfers                     — transfer between accounts
func (s *Server) NewRouter() http.Handler {
	mux := http.NewServeMux()

	// Account lifecycle
	mux.HandleFunc("POST /v1/accounts", s.HandleOpenAccount)

	// Balance query (current or point-in-time via ?as_of)
	mux.HandleFunc("GET /v1/accounts/{id}/balance", s.HandleBalance)

	// Audit trail (full history, optionally time-bounded via ?from&to)
	mux.HandleFunc("GET /v1/accounts/{id}/audit", s.HandleAudit)

	// Money movements
	mux.HandleFunc("POST /v1/accounts/{id}/deposits", s.HandleDeposit)
	mux.HandleFunc("POST /v1/accounts/{id}/withdrawals", s.HandleWithdraw)
	mux.HandleFunc("POST /v1/transfers", s.HandleTransfer)

	// Health check — for load balancers, Docker health checks, k8s liveness probes.
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})

	// Apply middleware (outermost = applied last, innermost = applied first).
	return CORS(RequestID(Logger(Recovery(Timeout(10 * time.Second)(mux)))))
}
