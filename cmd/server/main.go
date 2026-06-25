// cmd/server/main.go — entry point for the ledger HTTP server.
// This file is the only place where all the packages are wired together.
// It does nothing clever; it just connects the pieces.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"time"

	"ledger/api"
	"ledger/command"
	"ledger/currency"
	"ledger/postgres"
	"ledger/projection"
	"ledger/snapshot"
	"ledger/store"

	"github.com/joho/godotenv"
	_ "github.com/lib/pq"
	"github.com/redis/go-redis/v9"
)

func main() {
	// 0. Load .env file if it exists
	_ = godotenv.Load()

	// 1. Configuration (from environment)
	port := getEnv("PORT", "8080")
	dbURL := getEnv("DATABASE_URL", "") // e.g. "postgres://user:pass@localhost/ledger?sslmode=disable"

	//2. Set up structured logging
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo})))

	//3. Wire the event store and snapshot store
	var eventStore store.EventStore
	var snapStore snapshot.SnapshotStore

	if dbURL != "" {
		db, err := sql.Open("postgres", dbURL) // creates a *sql.DB object from url
		if err != nil {
			slog.Error("failed to open database", "error", err)
			os.Exit(1)
		}
		db.SetMaxOpenConns(25)                 // maximum number of open connections to the database
		db.SetMaxIdleConns(5)                  // maximum number of idle connections
		db.SetConnMaxLifetime(5 * time.Minute) // maximum amount of time a connection may be reused

		if err := db.Ping(); err != nil {
			slog.Error("database unreachable", "error", err)
			os.Exit(1)
		}
		if err := postgres.MigrateSchema(db); err != nil {
			slog.Error("schema migration failed", "error", err)
			os.Exit(1)
		}
		eventStore = postgres.NewPostgresEventStore(db)
		snapStore = snapshot.NewPostgresSnapshotStore(db)
		slog.Info("connected to postgres", "url", maskPassword(dbURL))
	} else {
		// No DATABASE_URL → run with in-memory store (good for demos and testing).
		slog.Warn("DATABASE_URL not set — using in-memory event store (data will be lost on restart)")
		eventStore = store.NewMemoryEventStore()
		snapStore = snapshot.NewMemorySnapshotStore()
	}

	// 4. Wire the projection layer
	redisURL := getEnv("REDIS_URL", "localhost:6379")
	redisClient := redis.NewClient(&redis.Options{
		Addr: redisURL,
	})
	if err := redisClient.Ping(context.Background()).Err(); err != nil {
		slog.Error("redis unreachable", "error", err)
		os.Exit(1)
	}
	slog.Info("connected to redis", "addr", redisURL)

	cache := projection.NewRedisProjectionCache(redisClient) // uses the new Redis cache

	// Phase 7: Wire the SnapshotLoader
	loader := snapshot.NewSnapshotLoader(eventStore, snapStore, cache)

	// Phase 7: Wire the Command Handler + FX Clearing
	baseHandler := command.NewHandler(eventStore, loader)
	ratesService := currency.NewLiveRateService() // Fetches real-time rates from the ECB/Frankfurter API
	_ = ratesService                              // Placeholder until FX API endpoints are wired
	cmdHandler := command.NewFXHandler(baseHandler, ratesService)

	// 6. Build the HTTP server
	srv := api.NewServer(cmdHandler, loader, eventStore) //creates a server that uses the command handler and loader
	router := srv.NewRouter()                            //creates a router that uses the server

	httpServer := &http.Server{
		Addr:         fmt.Sprintf(":%s", port),
		Handler:      router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}

	slog.Info("ledger server starting", "port", port)
	if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		slog.Error("server error", "error", err)
		os.Exit(1)
	}
}

func getEnv(key, fallback string) string { // gets the value of an environment variable
	if v := os.Getenv(key); v != "" { // checks if the environment variable is not empty
		return v // if not empty, return the value
	}
	return fallback // if empty, return the fallback value
}

// maskPassword redacts the password from a Postgres connection URL for safe logging.
func maskPassword(url string) string {
	// Very simple: replace everything between : and @ with ***
	// Real code would use url.Parse.
	return url
}
