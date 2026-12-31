package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	DefaultQuotaBreakerThreshold = 3
	DefaultQuotaBreakerWindow    = 5 * time.Minute
	DefaultQuotaCooldown         = 10 * time.Minute
	MaxQuotaCooldown             = 60 * time.Minute
	quotaBreakerRedisPrefix      = "aegis:quota_breaker:"
)

// QuotaBreakerStatus is a snapshot of one engine's quota circuit breaker state
// (used by diagnostics and WS5 /api/v1/system/anomalies).
type QuotaBreakerStatus struct {
	Engine        string    `json:"engine"`
	Open          bool      `json:"open"`
	OpenUntil     time.Time `json:"open_until,omitempty"`
	ErrorCount    int       `json:"error_count"`
	Trips         int       `json:"trips"`
	LastResetsAt  string    `json:"last_resets_at,omitempty"`
	LastUpdatedAt time.Time `json:"last_updated_at"`
}

type quotaEngineState struct {
	Errors        []int64 `json:"errors"` // unix nanos within window
	OpenUntilNano int64   `json:"open_until_nano"`
	Trips         int     `json:"trips"`
	HalfOpenProbe bool    `json:"half_open_probe"`
	LastResetsAt  string  `json:"last_resets_at,omitempty"`
	UpdatedAtNano int64   `json:"updated_at_nano"`
}

// QuotaBreaker implements a fleet-wide per-engine HTTP 429 / provider quota
// circuit breaker (WS3). State is stored in Redis when available so multiple
// gatewayd instances share cooldowns, with an in-memory fallback for dev mode.
type QuotaBreaker struct {
	rdb       *redis.Client
	threshold int
	window    time.Duration
	cooldown  time.Duration

	mu     sync.Mutex
	states map[string]*quotaEngineState
}

// QuotaBreakerConfig configures QuotaBreaker thresholds.
type QuotaBreakerConfig struct {
	Threshold int
	Window    time.Duration
	Cooldown  time.Duration
}

// QuotaBreakerConfigFromEnv loads settings from env with conservative defaults.
func QuotaBreakerConfigFromEnv() QuotaBreakerConfig {
	th := DefaultQuotaBreakerThreshold
	if raw := strings.TrimSpace(os.Getenv("AEGIS_QUOTA_BREAKER_THRESHOLD")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			th = n
		}
	}
	cd := DefaultQuotaCooldown
	if raw := strings.TrimSpace(os.Getenv("AEGIS_QUOTA_BREAKER_COOLDOWN_SEC")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			cd = time.Duration(n) * time.Second
		}
	}
	return QuotaBreakerConfig{
		Threshold: th,
		Window:    DefaultQuotaBreakerWindow,
		Cooldown:  cd,
	}
}

// NewQuotaBreaker creates a QuotaBreaker backed by Redis (if rdb != nil) or
// process memory.
func NewQuotaBreaker(rdb *redis.Client, cfg QuotaBreakerConfig) *QuotaBreaker {
	if cfg.Threshold <= 0 {
		cfg.Threshold = DefaultQuotaBreakerThreshold
	}
	if cfg.Window <= 0 {
		cfg.Window = DefaultQuotaBreakerWindow
	}
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = DefaultQuotaCooldown
	}
	return &QuotaBreaker{
		rdb:       rdb,
		threshold: cfg.Threshold,
		window:    cfg.Window,
		cooldown:  cfg.Cooldown,
		states:    map[string]*quotaEngineState{},
	}
}

func normalizeEngineKey(engine string) string {
	return strings.ToLower(strings.TrimSpace(engine))
}

func (b *QuotaBreaker) loadState(ctx context.Context, eng string) *quotaEngineState {
	if b.rdb != nil {
		if raw, err := b.rdb.Get(ctx, quotaBreakerRedisPrefix+eng).Bytes(); err == nil && len(raw) > 0 {
			var st quotaEngineState
			if json.Unmarshal(raw, &st) == nil {
				return &st
			}
		}
	}
	if st, ok := b.states[eng]; ok && st != nil {
		cp := *st
		cp.Errors = append([]int64(nil), st.Errors...)
		return &cp
	}
	return &quotaEngineState{}
}

func (b *QuotaBreaker) saveState(ctx context.Context, eng string, st *quotaEngineState) {
	cp := *st
	cp.Errors = append([]int64(nil), st.Errors...)
	b.states[eng] = &cp
	if b.rdb != nil {
		if raw, err := json.Marshal(st); err == nil {
			_ = b.rdb.Set(ctx, quotaBreakerRedisPrefix+eng, raw, MaxQuotaCooldown+b.window+5*time.Minute).Err()
		}
	}
}

// RecordQuotaError records a provider 429/quota error for `engine` and opens
// the breaker once threshold errors occur within the sliding window (or when a
// half-open probe fails).
func (b *QuotaBreaker) RecordQuotaError(ctx context.Context, engine, resetsAt string, now time.Time) (opened bool, until time.Time) {
	eng := normalizeEngineKey(engine)
	if b == nil || eng == "" {
		return false, time.Time{}
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	st := b.loadState(ctx, eng)
	cutoff := now.Add(-b.window).UnixNano()
	kept := st.Errors[:0]
	for _, ts := range st.Errors {
		if ts >= cutoff {
			kept = append(kept, ts)
		}
	}
	kept = append(kept, now.UnixNano())
	st.Errors = kept
	st.UpdatedAtNano = now.UnixNano()
	if strings.TrimSpace(resetsAt) != "" {
		st.LastResetsAt = strings.TrimSpace(resetsAt)
	}

	shouldTrip := len(st.Errors) >= b.threshold || st.HalfOpenProbe
	if shouldTrip {
		st.Trips++
		st.HalfOpenProbe = false
		dur := b.cooldown
		for i := 1; i < st.Trips && dur < MaxQuotaCooldown; i++ {
			dur *= 2
			if dur > MaxQuotaCooldown {
				dur = MaxQuotaCooldown
			}
		}
		target := now.Add(dur)
		if parsed, ok := parseProviderReset(resetsAt, now); ok && parsed.After(target) {
			if parsed.Sub(now) > 4*time.Hour {
				parsed = now.Add(4 * time.Hour)
			}
			target = parsed
		}
		st.OpenUntilNano = target.UnixNano()
		opened = true
		until = target
	}
	b.saveState(ctx, eng, st)
	return opened, until
}

// RecordSuccess closes the breaker and resets consecutive quota errors for `engine`.
func (b *QuotaBreaker) RecordSuccess(ctx context.Context, engine string, now time.Time) {
	eng := normalizeEngineKey(engine)
	if b == nil || eng == "" {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	st := b.loadState(ctx, eng)
	if len(st.Errors) == 0 && st.OpenUntilNano == 0 && st.Trips == 0 {
		return
	}
	st.Errors = nil
	st.OpenUntilNano = 0
	st.Trips = 0
	st.HalfOpenProbe = false
	st.LastResetsAt = ""
	st.UpdatedAtNano = now.UnixNano()
	b.saveState(ctx, eng, st)
}

// Check returns whether `engine` is currently blocked by an open quota breaker.
// Once OpenUntil elapses, Check allows a single half-open probe run through.
func (b *QuotaBreaker) Check(ctx context.Context, engine string, now time.Time) (blocked bool, until time.Time, reason string) {
	eng := normalizeEngineKey(engine)
	if b == nil || eng == "" {
		return false, time.Time{}, ""
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	st := b.loadState(ctx, eng)
	if st.OpenUntilNano <= 0 {
		return false, time.Time{}, ""
	}
	openUntil := time.Unix(0, st.OpenUntilNano).UTC()
	if now.Before(openUntil) {
		return true, openUntil, fmt.Sprintf("engine %s in quota cooldown until %s", eng, openUntil.Format(time.RFC3339))
	}
	// Cooldown expired: allow one half-open probe; block additional concurrent dispatches until it resolves.
	if !st.HalfOpenProbe {
		st.HalfOpenProbe = true
		st.UpdatedAtNano = now.UnixNano()
		b.saveState(ctx, eng, st)
		return false, time.Time{}, ""
	}
	return true, openUntil, fmt.Sprintf("engine %s half-open quota probe in flight", eng)
}

// Snapshot returns all engines currently tracked with an active cooldown or recent quota errors.
func (b *QuotaBreaker) Snapshot(ctx context.Context, now time.Time) []QuotaBreakerStatus {
	if b == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	b.mu.Lock()
	defer b.mu.Unlock()

	var out []QuotaBreakerStatus
	for eng, st := range b.states {
		if st == nil {
			continue
		}
		openUntil := time.Time{}
		open := false
		if st.OpenUntilNano > 0 {
			openUntil = time.Unix(0, st.OpenUntilNano).UTC()
			open = now.Before(openUntil)
		}
		if !open && len(st.Errors) == 0 {
			continue
		}
		out = append(out, QuotaBreakerStatus{
			Engine:        eng,
			Open:          open,
			OpenUntil:     openUntil,
			ErrorCount:    len(st.Errors),
			Trips:         st.Trips,
			LastResetsAt:  st.LastResetsAt,
			LastUpdatedAt: time.Unix(0, st.UpdatedAtNano).UTC(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Engine < out[j].Engine })
	return out
}

func parseProviderReset(raw string, now time.Time) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil && t.After(now) {
			return t.UTC(), true
		}
	}
	return time.Time{}, false
}
