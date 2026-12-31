package budget

import (
	"context"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/queue"
	"github.com/redis/go-redis/v9"
)

const (
	DefaultWorkspaceMaxRunsPerHour = 60
	DefaultGlobalMaxRunsPerHour    = 200
	burnRateRedisPrefix            = "aegis:burn:"
)

// BurnRateConfig configures rolling 1-hour run and spend safety ceilings (WS3).
type BurnRateConfig struct {
	WorkspaceMaxRunsPerHour int
	GlobalMaxRunsPerHour    int
	WorkspaceMaxUSDPerHour  float64 // 0 = disabled (opt-in)
}

// BurnRateConfigFromEnv parses AEGIS_WORKSPACE_MAX_RUNS_PER_HOUR,
// AEGIS_GLOBAL_MAX_RUNS_PER_HOUR, and AEGIS_WORKSPACE_MAX_USD_PER_HOUR.
func BurnRateConfigFromEnv() BurnRateConfig {
	wsMax := parseEnvIntAllowZero("AEGIS_WORKSPACE_MAX_RUNS_PER_HOUR", DefaultWorkspaceMaxRunsPerHour)
	globMax := parseEnvIntAllowZero("AEGIS_GLOBAL_MAX_RUNS_PER_HOUR", DefaultGlobalMaxRunsPerHour)
	var wsUSD float64
	if raw := strings.TrimSpace(os.Getenv("AEGIS_WORKSPACE_MAX_USD_PER_HOUR")); raw != "" {
		if f, err := strconv.ParseFloat(raw, 64); err == nil && f > 0 {
			wsUSD = f
		}
	}
	return BurnRateConfig{
		WorkspaceMaxRunsPerHour: wsMax,
		GlobalMaxRunsPerHour:    globMax,
		WorkspaceMaxUSDPerHour:  wsUSD,
	}
}

func parseEnvIntAllowZero(key string, def int) int {
	raw, ok := os.LookupEnv(key)
	if !ok || strings.TrimSpace(raw) == "" {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 0 {
		return def
	}
	return n
}

// BurnRateAlertItem describes a workspace or global ceiling at >=80% utilization.
type BurnRateAlertItem struct {
	Scope       string  `json:"scope"` // "global" | "workspace"
	WorkspaceID string  `json:"workspace_id,omitempty"`
	CurrentRuns int     `json:"current_runs"`
	LimitRuns   int     `json:"limit_runs"`
	Utilization float64 `json:"utilization"`
}

// BurnRateGuard enforces rolling 1-hour fleet and per-workspace run/spend caps
// using Redis sorted sets (HA) with an in-memory fallback (standalone/dev).
type BurnRateGuard struct {
	rdb *redis.Client
	cfg BurnRateConfig

	mu      sync.Mutex
	runs    map[string][]time.Time
	usd     map[string][]usdEntry
	tracked map[string]bool // workspace IDs seen in current process
}

type usdEntry struct {
	at  time.Time
	usd float64
}

// NewBurnRateGuard constructs a BurnRateGuard.
func NewBurnRateGuard(rdb *redis.Client, cfg BurnRateConfig) *BurnRateGuard {
	return &BurnRateGuard{
		rdb:     rdb,
		cfg:     cfg,
		runs:    map[string][]time.Time{},
		usd:     map[string][]usdEntry{},
		tracked: map[string]bool{},
	}
}

// CheckAndRecordRun checks global and per-workspace rolling 1-hour limits.
// Returns queue.ErrBurnRateExceeded (wrapped with scope detail) when blocked.
func (g *BurnRateGuard) CheckAndRecordRun(ctx context.Context, workspaceID string, now time.Time) error {
	if g == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ws := strings.TrimSpace(workspaceID)
	if g.cfg.GlobalMaxRunsPerHour > 0 {
		ok, cur := g.allowRun(ctx, "global", g.cfg.GlobalMaxRunsPerHour, now, false)
		if !ok {
			return fmt.Errorf("%w: global runs/hour %d/%d", queue.ErrBurnRateExceeded, cur, g.cfg.GlobalMaxRunsPerHour)
		}
	}
	if ws != "" && g.cfg.WorkspaceMaxRunsPerHour > 0 {
		ok, cur := g.allowRun(ctx, "ws:"+ws, g.cfg.WorkspaceMaxRunsPerHour, now, false)
		if !ok {
			return fmt.Errorf("%w: workspace %s runs/hour %d/%d", queue.ErrBurnRateExceeded, ws, cur, g.cfg.WorkspaceMaxRunsPerHour)
		}
	}
	if ws != "" && g.cfg.WorkspaceMaxUSDPerHour > 0 {
		spent := g.spentUSD(ws, now)
		if spent >= g.cfg.WorkspaceMaxUSDPerHour {
			return fmt.Errorf("%w: workspace %s spend/hour $%.2f/$%.2f", queue.ErrBurnRateExceeded, ws, spent, g.cfg.WorkspaceMaxUSDPerHour)
		}
	}
	// Passed all checks: record into both windows.
	if g.cfg.GlobalMaxRunsPerHour > 0 {
		_, _ = g.allowRun(ctx, "global", g.cfg.GlobalMaxRunsPerHour, now, true)
	}
	if ws != "" {
		g.mu.Lock()
		g.tracked[ws] = true
		g.mu.Unlock()
		if g.cfg.WorkspaceMaxRunsPerHour > 0 {
			_, _ = g.allowRun(ctx, "ws:"+ws, g.cfg.WorkspaceMaxRunsPerHour, now, true)
		}
	}
	return nil
}

// RecordCost records run cost toward the workspace's rolling 1-hour USD window.
func (g *BurnRateGuard) RecordCost(workspaceID string, costUSD float64, now time.Time) {
	if g == nil || costUSD <= 0 || strings.TrimSpace(workspaceID) == "" {
		return
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	ws := strings.TrimSpace(workspaceID)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.tracked[ws] = true
	cutoff := now.Add(-time.Hour)
	list := g.usd[ws]
	kept := list[:0]
	for _, e := range list {
		if e.at.After(cutoff) {
			kept = append(kept, e)
		}
	}
	g.usd[ws] = append(kept, usdEntry{at: now, usd: costUSD})
}

// HighUtilization returns global and workspace entries currently at >= thresholdRatio
// (e.g. 0.80) of their 1-hour run ceiling, for WS5 /api/v1/system/anomalies.
func (g *BurnRateGuard) HighUtilization(ctx context.Context, thresholdRatio float64, now time.Time) []BurnRateAlertItem {
	if g == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if thresholdRatio <= 0 {
		thresholdRatio = 0.80
	}
	var out []BurnRateAlertItem
	if g.cfg.GlobalMaxRunsPerHour > 0 {
		cur := g.countRuns(ctx, "global", now)
		ratio := float64(cur) / float64(g.cfg.GlobalMaxRunsPerHour)
		if ratio >= thresholdRatio {
			out = append(out, BurnRateAlertItem{
				Scope:       "global",
				CurrentRuns: cur,
				LimitRuns:   g.cfg.GlobalMaxRunsPerHour,
				Utilization: ratio,
			})
		}
	}
	if g.cfg.WorkspaceMaxRunsPerHour > 0 {
		g.mu.Lock()
		wsList := make([]string, 0, len(g.tracked))
		for ws := range g.tracked {
			wsList = append(wsList, ws)
		}
		g.mu.Unlock()
		sort.Strings(wsList)
		for _, ws := range wsList {
			cur := g.countRuns(ctx, "ws:"+ws, now)
			ratio := float64(cur) / float64(g.cfg.WorkspaceMaxRunsPerHour)
			if ratio >= thresholdRatio {
				out = append(out, BurnRateAlertItem{
					Scope:       "workspace",
					WorkspaceID: ws,
					CurrentRuns: cur,
					LimitRuns:   g.cfg.WorkspaceMaxRunsPerHour,
					Utilization: ratio,
				})
			}
		}
	}
	return out
}

func (g *BurnRateGuard) spentUSD(ws string, now time.Time) float64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	cutoff := now.Add(-time.Hour)
	var sum float64
	kept := g.usd[ws][:0]
	for _, e := range g.usd[ws] {
		if e.at.After(cutoff) {
			kept = append(kept, e)
			sum += e.usd
		}
	}
	g.usd[ws] = kept
	return sum
}

func (g *BurnRateGuard) countRuns(ctx context.Context, key string, now time.Time) int {
	if g.rdb != nil {
		rkey := burnRateRedisPrefix + key
		cutoff := fmt.Sprintf("%d", now.Add(-time.Hour).UnixNano())
		_ = g.rdb.ZRemRangeByScore(ctx, rkey, "-inf", cutoff).Err()
		if n, err := g.rdb.ZCard(ctx, rkey).Result(); err == nil {
			return int(n)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	cutoff := now.Add(-time.Hour)
	pruned := pruneTimes(g.runs[key], cutoff)
	g.runs[key] = pruned
	return len(pruned)
}

func (g *BurnRateGuard) allowRun(ctx context.Context, key string, limit int, now time.Time, record bool) (bool, int) {
	if g.rdb != nil {
		rkey := burnRateRedisPrefix + key
		cutoff := fmt.Sprintf("%d", now.Add(-time.Hour).UnixNano())
		pipe := g.rdb.Pipeline()
		pipe.ZRemRangeByScore(ctx, rkey, "-inf", cutoff)
		card := pipe.ZCard(ctx, rkey)
		if _, err := pipe.Exec(ctx); err == nil {
			cur := int(card.Val())
			if cur >= limit {
				return false, cur
			}
			if record {
				nowNano := now.UnixNano()
				p2 := g.rdb.Pipeline()
				p2.ZAdd(ctx, rkey, redis.Z{Score: float64(nowNano), Member: fmt.Sprintf("%d:%d", nowNano, cur)})
				p2.Expire(ctx, rkey, time.Hour+time.Minute)
				_, _ = p2.Exec(ctx)
				return true, cur + 1
			}
			return true, cur
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	cutoff := now.Add(-time.Hour)
	pruned := pruneTimes(g.runs[key], cutoff)
	if len(pruned) >= limit {
		g.runs[key] = pruned
		return false, len(pruned)
	}
	if record {
		pruned = append(pruned, now)
	}
	g.runs[key] = pruned
	return true, len(pruned)
}

func pruneTimes(ts []time.Time, cutoff time.Time) []time.Time {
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
