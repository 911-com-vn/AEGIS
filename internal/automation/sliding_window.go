package automation

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// SlidingWindowLimiter enforces a distributed per-key count ceiling over a
// rolling window using Redis sorted sets, with a transparent in-memory
// fallback for standalone/dev deployments (WS2 & WS3).
type SlidingWindowLimiter struct {
	rdb    *redis.Client
	prefix string

	mu     sync.Mutex
	events map[string][]time.Time
}

// NewSlidingWindowLimiter creates a Redis-backed limiter when rdb != nil, or
// an in-memory fallback when rdb == nil.
func NewSlidingWindowLimiter(rdb *redis.Client, prefix string) *SlidingWindowLimiter {
	if prefix == "" {
		prefix = "aegis:sw:"
	}
	return &SlidingWindowLimiter{
		rdb:    rdb,
		prefix: prefix,
		events: map[string][]time.Time{},
	}
}

// Allow checks whether `key` is below `limit` within `window` and records the
// event if allowed. A limit <= 0 disables throttling.
func (l *SlidingWindowLimiter) Allow(ctx context.Context, key string, limit int, window time.Duration, now time.Time) (bool, int, error) {
	if l == nil || limit <= 0 || window <= 0 {
		return true, 0, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if l.rdb != nil {
		return l.allowRedis(ctx, key, limit, window, now)
	}
	return l.allowMemory(key, limit, window, now), l.countMemory(key, window, now), nil
}

// Count returns the current number of recorded events for `key` in `window`.
func (l *SlidingWindowLimiter) Count(ctx context.Context, key string, window time.Duration, now time.Time) (int, error) {
	if l == nil || window <= 0 {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if l.rdb != nil {
		rkey := l.prefix + key
		minScore := fmt.Sprintf("%d", now.Add(-window).UnixNano())
		_ = l.rdb.ZRemRangeByScore(ctx, rkey, "-inf", minScore).Err()
		n, err := l.rdb.ZCard(ctx, rkey).Result()
		return int(n), err
	}
	return l.countMemory(key, window, now), nil
}

func (l *SlidingWindowLimiter) allowRedis(ctx context.Context, key string, limit int, window time.Duration, now time.Time) (bool, int, error) {
	rkey := l.prefix + key
	cutoff := now.Add(-window).UnixNano()
	nowNano := now.UnixNano()
	pipe := l.rdb.Pipeline()
	pipe.ZRemRangeByScore(ctx, rkey, "-inf", fmt.Sprintf("%d", cutoff))
	cardCmd := pipe.ZCard(ctx, rkey)
	if _, err := pipe.Exec(ctx); err != nil {
		// Fail-open on Redis transient error? No, fall back to local memory so
		// a runaway loop cannot bypass protection if Redis blips.
		ok := l.allowMemory(key, limit, window, now)
		return ok, l.countMemory(key, window, now), nil
	}
	cur := int(cardCmd.Val())
	if cur >= limit {
		return false, cur, nil
	}
	member := fmt.Sprintf("%d:%d", nowNano, cur)
	pipe2 := l.rdb.Pipeline()
	pipe2.ZAdd(ctx, rkey, redis.Z{Score: float64(nowNano), Member: member})
	pipe2.Expire(ctx, rkey, window+time.Minute)
	_, _ = pipe2.Exec(ctx)
	return true, cur + 1, nil
}

func (l *SlidingWindowLimiter) allowMemory(key string, limit int, window time.Duration, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-window)
	pruned := pruneTimestamps(l.events[key], cutoff)
	if len(pruned) >= limit {
		l.events[key] = pruned
		return false
	}
	l.events[key] = append(pruned, now)
	return true
}

func (l *SlidingWindowLimiter) countMemory(key string, window time.Duration, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	cutoff := now.Add(-window)
	pruned := pruneTimestamps(l.events[key], cutoff)
	l.events[key] = pruned
	return len(pruned)
}

func pruneTimestamps(ts []time.Time, cutoff time.Time) []time.Time {
	if len(ts) == 0 {
		return nil
	}
	out := ts[:0]
	for _, t := range ts {
		if t.After(cutoff) {
			out = append(out, t)
		}
	}
	return out
}
