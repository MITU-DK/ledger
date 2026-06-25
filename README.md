# Nexus Ledger

> **A high-performance, event-sourced core banking engine built in Go.**  
> Processes 449 financial transactions per second. Zero data corruption under extreme concurrent load.

---

## What This Is

Nexus Ledger is a production-grade financial ledger backend that implements the core patterns used inside real banking systems — event sourcing, double-entry bookkeeping, and optimistic concurrency control — built entirely from first principles in Go.

The goal was not to build a simple CRUD app with a "balance" column in a database. The goal was to build the kind of system where it is **mathematically impossible** to create or destroy money, even when 100 goroutines are hammering the same account at the same millisecond.

---

## Architecture

```
┌──────────────┐     HTTP/JSON     ┌────────────────────────────────────┐
│  React + Vite│ ──────────────── │         Go HTTP Server              │
│  (Nginx)     │                  │   api/ handlers + middleware stack  │
└──────────────┘                  └───────────────┬────────────────────┘
                                                  │
                        ┌─────────────────────────┼────────────────────┐
                        │                         │                    │
                ┌───────▼───────┐       ┌─────────▼──────┐   ┌────────▼───────┐
                │ Command Layer  │       │ Projection Layer│   │  Snapshot Store │
                │  (OCC writes) │       │ (Redis cache)  │   │  (event replay) │
                └───────┬───────┘       └────────────────┘   └────────────────┘
                        │
                ┌───────▼──────────────────────────────┐
                │        PostgreSQL 16                  │
                │  events table (append-only)           │
                │  snapshots table                      │
                │  UNIQUE(account_id, sequence_number)  │
                └──────────────────────────────────────┘
```

### Core Design Decisions

| Pattern | Why We Use It |
|---|---|
| **Event Sourcing** | Every state change is an immutable append-only event. The ledger is the truth. Balances are derived, never stored. |
| **Optimistic Concurrency Control** | PostgreSQL enforces a `UNIQUE(account_id, sequence_number)` constraint. Two concurrent writes to the same account race for the next sequence number — only one wins. The other retries. No locks, no deadlocks. |
| **Double-Entry Bookkeeping** | Every transfer debits one account and credits another in a single atomic transaction. `Total money in = Total money out`. Always. |
| **Redis Projection Cache** | Balance reads are served from in-memory Redis, keeping read latency under 1ms. PostgreSQL is only touched on writes. |
| **Snapshot Store** | Accounts with thousands of events don't replay all history on every read — snapshots checkpoint state periodically. |

---

## Load Test Results

Two k6 campaigns were run to prove correctness and performance.

### Phase 1 — Raw Throughput (50 VUs, 500 accounts)

| Metric | Result |
|---|---|
| ✅ Successful Transfers | **23,922** |
| 🚀 Throughput | **449 transfers / second** |
| ⏱ p95 Latency | **158.9 ms** |
| ❌ Hard Errors (5xx) | **0** |
| 💰 Money Conservation | **$500,000.00 → $500,000.00 (Δ $0.00)** |

### Phase 2 — OCC Contention Stress Test (100 VUs, 1 account pair)

All 100 virtual users simultaneously transferred from the **same source account** — the worst possible scenario for concurrency bugs.

| Metric | Result |
|---|---|
| ✅ Successful Transfers | **2,189** |
| 🔄 OCC Conflicts (409) | **8,127** *(expected — system correctly resolved every race)* |
| ❌ Hard Errors (5xx) | **0** |
| ⏱ p95 Latency | **479 ms** |
| 💰 Money Conservation | **$100,000.00 → $100,000.00 (Δ $0.00)** |

> The 8,127 HTTP 409 responses are not failures — they are the OCC mechanism working exactly as designed. Every single one was resolved cleanly. Not one penny was created or destroyed.

---

## Tech Stack

| Layer | Technology |
|---|---|
| Backend | Go 1.24, standard `net/http` |
| Database | PostgreSQL 16 (event store, snapshot store) |
| Cache | Redis 7 (projection / read model) |
| Frontend | React 19, TypeScript, Vite, Tailwind CSS |
| Load Testing | k6 |
| Containerization | Docker, Docker Compose |

---

## Project Structure

```
ledger/
├── api/              # HTTP handlers, middleware (CORS, logging, recovery, timeout)
├── cmd/server/       # Entry point — wires everything together
├── command/          # Write side: OCC handler with retry logic
├── currency/         # Live FX rate service (ECB/Frankfurter API)
├── domain/           # Core types: Account, Event, Transaction
├── postgres/         # PostgreSQL event store + schema migrations
├── projection/       # Read side: Redis-backed balance projections
├── snapshot/         # Snapshot store to speed up event replay
├── store/            # EventStore interface + in-memory implementation
├── scripts/          # k6 load test scripts
├── frontend/         # React application
│   ├── src/
│   │   ├── pages/    # Home dashboard, Audit Trail
│   │   ├── components/ # Modals: Deposit, Withdraw, Transfer, Create Account
│   │   └── api.ts    # Axios API client
│   └── Dockerfile
├── Dockerfile        # Multi-stage Go build → distroless runtime
└── docker-compose.yml
```

---

## Quick Start

### Option 1 — Docker (Recommended)

Zero dependencies required. Just Docker.

```bash
git clone <your-repo-url>
cd ledger
docker compose up --build
```

| Service | URL |
|---|---|
| React Frontend | http://localhost:3000 |
| Go Backend API | http://localhost:8080 |
| PostgreSQL | localhost:5434 |
| Redis | localhost:6379 |

### Option 2 — Local Development

**Prerequisites:** Go 1.24+, Node.js 22+, PostgreSQL 16, Redis 7

```bash
# 1. Start infrastructure
docker compose up postgres redis -d

# 2. Set environment variables
export DATABASE_URL="postgres://postgres:postgres@localhost:5434/ledger?sslmode=disable"
export REDIS_URL="localhost:6379"

# 3. Start the Go backend
go run cmd/server/main.go

# 4. In a new terminal — start the React frontend
cd frontend
npm install
npm run dev
```

Frontend: http://localhost:5173  
Backend: http://localhost:8080

---

## API Reference

All endpoints are under `/v1`.

```
POST   /v1/accounts                     Create a new account
GET    /v1/accounts/{id}/balance        Get current balance (or ?as_of= for point-in-time)
GET    /v1/accounts/{id}/audit          Full immutable audit trail (?from=&to= optional)
POST   /v1/accounts/{id}/deposits       Deposit funds
POST   /v1/accounts/{id}/withdrawals    Withdraw funds
POST   /v1/transfers                    Transfer between accounts
GET    /healthz                         Health check
```

**Example — Create an account:**
```bash
curl -X POST http://localhost:8080/v1/accounts \
  -H "Content-Type: application/json" \
  -d '{"account_id":"alice","owner_name":"Alice","currency":"USD","account_type":"ASSET"}'
```

**Example — Transfer $50:**
```bash
curl -X POST http://localhost:8080/v1/transfers \
  -H "Content-Type: application/json" \
  -d '{"from_account_id":"alice","to_account_id":"bob","amount":5000,"currency":"USD"}'
```

---

## Running Load Tests

```bash
# Install k6: https://k6.io/docs/get-started/installation/

# Phase 1 — 449 TPS throughput test (50 VUs, 500 independent accounts)
k6 run scripts/load_test_throughput.js

# Phase 2 — OCC contention test (100 VUs all hitting the same account)
k6 run scripts/load_test_contention.js
```



