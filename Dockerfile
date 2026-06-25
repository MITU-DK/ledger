# ─── Stage 1: Build ───────────────────────────────────────────────────────────
# Use the official Go image to compile. We use a specific version to keep builds
# reproducible. "bookworm" is Debian 12, giving us a full build environment.
FROM golang:1.24-bookworm AS builder

WORKDIR /app

# Copy dependency files first — Docker caches this layer.
# If go.mod/go.sum haven't changed, Docker skips re-downloading modules.
COPY go.mod go.sum ./
RUN go mod download

# Copy the rest of the source code
COPY . .

# Compile a static binary. CGO_ENABLED=0 means no C libraries — the binary
# will run on any Linux image, including the tiny "scratch" or "distroless" images.
# -ldflags="-s -w" strips debug symbols, shrinking the binary significantly.
RUN CGO_ENABLED=0 GOOS=linux go build \
    -ldflags="-s -w" \
    -o /ledger-server \
    ./cmd/server/main.go

# ─── Stage 2: Runtime ─────────────────────────────────────────────────────────
# distroless/static has no shell, no package manager — just the bare minimum
# to run a static Go binary. This is a security best practice: there's nothing
# an attacker can use even if they somehow get in.
FROM gcr.io/distroless/static-debian12

WORKDIR /app

# Copy only the compiled binary from the builder stage
COPY --from=builder /ledger-server .

# The server listens on 8080 by default (configurable via PORT env var)
EXPOSE 8080

# Run as a non-root user for security (distroless provides "nonroot")
USER nonroot:nonroot

ENTRYPOINT ["/app/ledger-server"]
