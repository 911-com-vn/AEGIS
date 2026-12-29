package redact

import (
	"context"
	"fmt"
	"strconv"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// DF-19 / DIFY-SEC-07 / R40: Atomic rate limiter with per-caller and global
// ceilings. Redis counters are always created WITH their TTL in one command
// (SET key 0 NX EX window, then INCR) so a crash can never leave a permanent
// immortal lock key.

type RateLimitDecision struct {
	Allowed      bool
	RetryAfter   time.Duration
	CallerCount  int64
	GlobalCount  int64
	ScopeBlocked string // "" | "caller" | "global"
}

func (d RateLimitDecision) RetryAfterHeader() string {
	secs := int64(d.RetryAfter.Seconds())
	if secs < 1 {
		secs = 1
	}
	return strconv.FormatInt(secs, 10)
}

var atomicIncrWithTTL = redis.NewScript(`
local exists = redis.call("SET", KEYS[1], 0, "NX", "EX", ARGV[1])
local count = redis.call("INCR", KEYS[1])
local ttl = redis.call("TTL", KEYS[1])
if ttl < 0 then
  redis.call("EXPIRE", KEYS[1], ARGV[1])
  ttl = tonumber(ARGV[1])
end
return {count, ttl}`)

// RedisRateLimiter enforces both a per-address and a deployment-wide ceiling
// using non-colliding key namespaces.
type RedisRateLimiter struct {
	Client       redis.UniversalClient
	Prefix       string
	Window       time.Duration
	PerCallerMax int64
	GlobalMax    int64
}

func (r *RedisRateLimiter) Allow(ctx context.Context, callerKey string) (RateLimitDecision, error) {
	if r == nil || r.Client == nil {
		return RateLimitDecision{Allowed: true}, nil
	}
	win := r.Window
	if win <= 0 {
		win = time.Minute
	}
	winSecs := int64(win.Seconds())
	if winSecs < 1 {
		winSecs = 1
	}
	prefix := r.Prefix
	if prefix == "" {
		prefix = "aegis:rl:"
	}

	// Separate keyspaces prevent caller IP collisions with the global ceiling.
	cKey := prefix + "c:" + callerKey
	cRes, err := atomicIncrWithTTL.Run(ctx, r.Client, []string{cKey}, winSecs).Int64Slice()
	if err != nil {
		return RateLimitDecision{}, fmt.Errorf("rate limit caller incr: %w", err)
	}
	cCount, cTTL := cRes[0], cRes[1]

	var gCount, gTTL int64
	if r.GlobalMax > 0 {
		gKey := prefix + "global"
		gRes, err := atomicIncrWithTTL.Run(ctx, r.Client, []string{gKey}, winSecs).Int64Slice()
		if err != nil {
			return RateLimitDecision{}, fmt.Errorf("rate limit global incr: %w", err)
		}
		gCount, gTTL = gRes[0], gRes[1]
	}

	if r.PerCallerMax > 0 && cCount > r.PerCallerMax {
		return RateLimitDecision{
			Allowed:      false,
			RetryAfter:   time.Duration(maxInt64(cTTL, 1)) * time.Second,
			CallerCount:  cCount,
			GlobalCount:  gCount,
			ScopeBlocked: "caller",
		}, nil
	}
	if r.GlobalMax > 0 && gCount > r.GlobalMax {
		return RateLimitDecision{
			Allowed:      false,
			RetryAfter:   time.Duration(maxInt64(gTTL, 1)) * time.Second,
			CallerCount:  cCount,
			GlobalCount:  gCount,
			ScopeBlocked: "global",
		}, nil
	}
	return RateLimitDecision{
		Allowed:     true,
		CallerCount: cCount,
		GlobalCount: gCount,
	}, nil
}

// MemoryRateLimiter provides the same per-caller + global ceiling semantics
// for unit tests and single-process deployments.
type MemoryRateLimiter struct {
	mu           sync.Mutex
	Window       time.Duration
	PerCallerMax int64
	GlobalMax    int64
	Now          func() time.Time
	caller       map[string]memWindow
	global       memWindow
}

type memWindow struct {
	count int64
	reset time.Time
}

func (m *MemoryRateLimiter) Allow(callerKey string) RateLimitDecision {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.caller == nil {
		m.caller = map[string]memWindow{}
	}
	win := m.Window
	if win <= 0 {
		win = time.Minute
	}
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	cw := m.caller[callerKey]
	if now.After(cw.reset) || cw.reset.IsZero() {
		cw = memWindow{count: 0, reset: now.Add(win)}
	}
	cw.count++
	m.caller[callerKey] = cw

	gw := m.global
	if now.After(gw.reset) || gw.reset.IsZero() {
		gw = memWindow{count: 0, reset: now.Add(win)}
	}
	gw.count++
	m.global = gw

	if m.PerCallerMax > 0 && cw.count > m.PerCallerMax {
		return RateLimitDecision{
			Allowed:      false,
			RetryAfter:   cw.reset.Sub(now),
			CallerCount:  cw.count,
			GlobalCount:  gw.count,
			ScopeBlocked: "caller",
		}
	}
	if m.GlobalMax > 0 && gw.count > m.GlobalMax {
		return RateLimitDecision{
			Allowed:      false,
			RetryAfter:   gw.reset.Sub(now),
			CallerCount:  cw.count,
			GlobalCount:  gw.count,
			ScopeBlocked: "global",
		}
	}
	return RateLimitDecision{Allowed: true, CallerCount: cw.count, GlobalCount: gw.count}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
