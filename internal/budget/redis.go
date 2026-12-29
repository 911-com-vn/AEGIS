package budget

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

// RedisCycleDetector is the production CycleDetector. Each
// fingerprint is incremented atomically via INCR; the 24h TTL prevents
// stale cycles from blocking legitimate retries after a long pause.
//
// Production wiring per spec §F6.4. Cluster-wide consistency is
// guaranteed by Redis's single-threaded command execution.
type RedisCycleDetector struct {
	rdb *redis.Client
}

// NewRedisCycleDetector connects to Redis at addr ("host:port" or a
// redis:// / rediss:// URI carrying credentials).
func NewRedisCycleDetector(ctx context.Context, addr string) (*RedisCycleDetector, error) {
	opts := &redis.Options{Addr: addr}
	trimmed := strings.TrimSpace(addr)
	if strings.HasPrefix(trimmed, "redis://") || strings.HasPrefix(trimmed, "rediss://") {
		parsed, err := redis.ParseURL(trimmed)
		if err != nil {
			return nil, fmt.Errorf("budget/redis: %w", err)
		}
		opts = parsed
	}
	rdb := redis.NewClient(opts)
	if err := rdb.Ping(ctx).Err(); err != nil {
		return nil, fmt.Errorf("budget/redis: %w", err)
	}
	return &RedisCycleDetector{rdb: rdb}, nil
}

// Close releases the Redis client.
func (d *RedisCycleDetector) Close() error { return d.rdb.Close() }

// Register increments the count for the normalized fingerprint and
// rejects on the 3rd occurrence.
func (d *RedisCycleDetector) Register(ctx context.Context, fp Fingerprint, prompt string) error {
	key := "cycle:" + fp.TaskID + ":" + hash(fp.NodeID, fp.Engine, NormalizePrompt(prompt))
	n, err := d.rdb.Incr(ctx, key).Result()
	if err != nil {
		return err
	}
	// Keep the entry alive for 24h; reset TTL on every register
	// so an actively-cycling agent doesn't expire mid-loop.
	d.rdb.Expire(ctx, key, 24*time.Hour)
	if n >= 3 {
		return ErrCycleDetected
	}
	return nil
}
