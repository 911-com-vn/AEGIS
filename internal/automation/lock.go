package automation

import (
	"context"
	"errors"
	"fmt"
	"strings"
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

// NewRedisOccurrenceLocker connects to Redis at addr.
//
// addr is the value of AEGIS_REDIS_ADDR, which means "host:port" everywhere
// else in AEGIS — internal/queue (asynq), internal/budget (cycle detector),
// cmd/gatewayd — so that is the shape this takes. A full redis:// URL is
// also accepted, because that is the only form that can carry a password
// (the lessons doc records a deployment whose Redis requires auth).
//
// It used to require the URL form unconditionally. That made the locker
// fail to build its client for every host:port value the rest of the
// system accepts — "redis: invalid URL scheme: localhost" — and the caller
// then fell back to the lock-disabled path, so two gateway instances could
// double-fire the same automation.
func NewRedisOccurrenceLocker(ctx context.Context, addr string) (*RedisOccurrenceLocker, error) {
	opts, err := redisOptions(addr)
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

// redisOptions builds client options from an AEGIS_REDIS_ADDR value.
//
// A bare "host:port" is the canonical form here; a "redis://..." URL is
// parsed as one so a deployment with a password can still use it.
func redisOptions(addr string) (*redis.Options, error) {
	if addr == "" {
		return nil, errors.New("empty redis address")
	}
	if strings.Contains(addr, "://") {
		return redis.ParseURL(addr)
	}
	return &redis.Options{Addr: addr}, nil
}

func (l *RedisOccurrenceLocker) Acquire(ctx context.Context, key string, ttl time.Duration) (bool, error) {
	return l.rdb.SetNX(ctx, key, 1, ttl).Result()
}

func (l *RedisOccurrenceLocker) Close() error { return l.rdb.Close() }

// NoopLocker - single-instance dev mode (lock disabled, documented loud).
type NoopLocker struct{}

func (NoopLocker) Acquire(context.Context, string, time.Duration) (bool, error) { return true, nil }
