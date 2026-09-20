package automation

import (
	"context"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// OccurrenceLocker is the cross-process mutual exclusion for automation
// firing. The in-process occurrence idempotency (LastOccurrence) protects a
// SINGLE gateway; two gateway instances tick on their own clocks and would
// double-fire without this lock. Redis SET NX EX is the canonical primitive.
type OccurrenceLocker interface {
	// Acquire returns true when the lock was taken (caller fires), false
	// when another instance already claimed this occurrence.
	Acquire(ctx context.Context, key string, ttl time.Duration) (bool, error)
}

// RedisOccurrenceLocker - SET NX EX per occurrence key.
type RedisOccurrenceLocker struct {
	rdb *redis.Client
}

func NewRedisOccurrenceLocker(ctx context.Context, dsn string) (*RedisOccurrenceLocker, error) {
	opts, err := redis.ParseURL(dsn)
	if err != nil {
		return nil, fmt.Errorf("automation/redis: parse: %w", err)
	}
	rdb := redis.NewClient(opts)
	if err := rdb.Ping(ctx).Err(); err != nil {
		_ = rdb.Close()
		return nil, fmt.Errorf("automation/redis: ping: %w", err)
	}
	return &RedisOccurrenceLocker{rdb: rdb}, nil
}

func (l *RedisOccurrenceLocker) Acquire(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return l.rdb.SetNX(ctx, key, 1, ttl).Result()
}

func (l *RedisOccurrenceLocker) Close() error { return l.rdb.Close() }

// NoopLocker - single-instance dev mode (lock disabled, documented loud).
type NoopLocker struct{}

func (NoopLocker) Acquire(context.Context, string, time.Duration) (bool, error) { return true, nil }
