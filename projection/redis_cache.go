package projection

import (
	"context"
	"encoding/json"
	"ledger/domain"
	"log/slog"

	"github.com/redis/go-redis/v9"
)

// RedisProjectionCache is a Redis-backed distributed implementation of ProjectionCache.
// It uses JSON to serialize AccountState before storing it in Redis.
type RedisProjectionCache struct {
	client *redis.Client
}

// NewRedisProjectionCache creates a new Redis-backed projection cache.
func NewRedisProjectionCache(client *redis.Client) *RedisProjectionCache {
	return &RedisProjectionCache{client: client}
}

func (c *RedisProjectionCache) Get(accountID domain.AccountID) (AccountState, bool) {
	ctx := context.Background()
	val, err := c.client.Get(ctx, string(accountID)).Result()
	if err == redis.Nil {
		return AccountState{}, false
	} else if err != nil {
		slog.Error("redis cache get error", "error", err, "account_id", accountID)
		return AccountState{}, false // Treat errors as cache misses to keep the app running
	}

	var state AccountState
	if err := json.Unmarshal([]byte(val), &state); err != nil {
		slog.Error("redis cache unmarshal error", "error", err, "account_id", accountID)
		return AccountState{}, false
	}

	return state, true
}

func (c *RedisProjectionCache) Set(accountID domain.AccountID, state AccountState) {
	ctx := context.Background()
	b, err := json.Marshal(state)
	if err != nil {
		slog.Error("redis cache marshal error", "error", err, "account_id", accountID)
		return
	}

	err = c.client.Set(ctx, string(accountID), b, 0).Err() // 0 means no expiration
	if err != nil {
		slog.Error("redis cache set error", "error", err, "account_id", accountID)
	}
}

func (c *RedisProjectionCache) Invalidate(accountID domain.AccountID) {
	ctx := context.Background()
	err := c.client.Del(ctx, string(accountID)).Err()
	if err != nil {
		slog.Error("redis cache invalidate error", "error", err, "account_id", accountID)
	}
}
