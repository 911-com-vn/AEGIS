package cluster

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

// ErrFairShareDeferred is returned when a run is deferred by per-workspace
// fair-share limits or fast-lane reserve headroom (Phase 4).
var ErrFairShareDeferred = errors.New("fair share concurrency limit")

const (
	DefaultFastLaneReserveSlots   = 1
	DefaultFastLaneMinFleetCap    = 4
	fairShareRedisPrefix          = "aegis:active_ws:"
	fairShareSafetyTTL            = 45 * time.Minute
)

// FairShareConfig configures per-workspace concurrent run ceilings and
// interactive fast-lane slot reservation (Dify + PaperClip pattern, Phase 4).
type FairShareConfig struct {
	WorkspaceMaxConcurrent int // 0 = disabled (opt-in)
	FastLaneReserveSlots   int // slots reserved for lane="fast" when fleetTotalCap >= 4
}

// FairShareConfigFromEnv loads settings from env with conservative defaults.
func FairShareConfigFromEnv() FairShareConfig {
	wsMax := 0
	if raw := strings.TrimSpace(os.Getenv("AEGIS_WORKSPACE_MAX_CONCURRENT_RUNS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			wsMax = n
		}
	}
	reserve := DefaultFastLaneReserveSlots
	if raw, ok := os.LookupEnv("AEGIS_FAST_LANE_RESERVE_SLOTS"); ok && strings.TrimSpace(raw) != "" {
		if n, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil && n >= 0 {
			reserve = n
		}
	}
	return FairShareConfig{
		WorkspaceMaxConcurrent: wsMax,
		FastLaneReserveSlots:   reserve,
	}
}

// FairShareGuard prevents a single workspace/factory from monopolizing all
// node slots and reserves headroom for interactive fast-lane runs (Agent Chat).
type FairShareGuard struct {
	rdb *redis.Client
	cfg FairShareConfig

	mu      sync.Mutex
	active  map[string]map[string]struct{} // workspaceID -> set(runID)
	runToWS map[string]string              // runID -> workspaceID
}

// NewFairShareGuard creates a Redis-backed (or in-memory fallback) guard.
func NewFairShareGuard(rdb *redis.Client, cfg FairShareConfig) *FairShareGuard {
	return &FairShareGuard{
		rdb:     rdb,
		cfg:     cfg,
		active:  map[string]map[string]struct{}{},
		runToWS: map[string]string{},
	}
}

// FleetCapacity computes total configured capacity and currently free slots
// across all online active nodes with MaxConcurrency > 0.
func FleetCapacity(nodes []NodeStatus) (totalCap, freeSlots int) {
	for _, n := range nodes {
		if !n.Online || !n.Active || n.MaxConcurrency <= 0 {
			continue
		}
		totalCap += n.MaxConcurrency
		rem := n.MaxConcurrency - n.ActiveLoad
		if rem > 0 {
			freeSlots += rem
		}
	}
	return totalCap, freeSlots
}

// Acquire checks fast-lane reserve headroom and per-workspace concurrency cap.
// If permitted, records `runID` as active for `workspaceID`.
func (g *FairShareGuard) Acquire(ctx context.Context, workspaceID, runID, lane string, fleetTotalCap, fleetFreeSlots int) error {
	if g == nil {
		return nil
	}
	normLane := strings.ToLower(strings.TrimSpace(lane))
	if normLane != "fast" && g.cfg.FastLaneReserveSlots > 0 && fleetTotalCap >= DefaultFastLaneMinFleetCap {
		if fleetFreeSlots <= g.cfg.FastLaneReserveSlots {
			return fmt.Errorf("%w: fast-lane reserve (%d slot(s) kept for interactive runs; free=%d/%d)",
				ErrFairShareDeferred, g.cfg.FastLaneReserveSlots, fleetFreeSlots, fleetTotalCap)
		}
	}
	ws := strings.TrimSpace(workspaceID)
	rid := strings.TrimSpace(runID)
	if ws == "" || rid == "" || g.cfg.WorkspaceMaxConcurrent <= 0 {
		return nil
	}
	cur := g.countWorkspace(ctx, ws)
	if cur >= g.cfg.WorkspaceMaxConcurrent {
		return fmt.Errorf("%w: workspace %s active runs %d/%d",
			ErrFairShareDeferred, ws, cur, g.cfg.WorkspaceMaxConcurrent)
	}
	g.addActive(ctx, ws, rid)
	return nil
}

// ReleaseRun removes `runID` from its workspace's active set on terminal event.
func (g *FairShareGuard) ReleaseRun(ctx context.Context, runID string) {
	if g == nil {
		return
	}
	rid := strings.TrimSpace(runID)
	if rid == "" {
		return
	}
	g.mu.Lock()
	ws, ok := g.runToWS[rid]
	if ok {
		delete(g.runToWS, rid)
		if set := g.active[ws]; set != nil {
			delete(set, rid)
			if len(set) == 0 {
				delete(g.active, ws)
			}
		}
	}
	g.mu.Unlock()
	if ok && g.rdb != nil {
		_ = g.rdb.SRem(ctx, fairShareRedisPrefix+ws, rid).Err()
	}
}

func (g *FairShareGuard) countWorkspace(ctx context.Context, ws string) int {
	if g.rdb != nil {
		if n, err := g.rdb.SCard(ctx, fairShareRedisPrefix+ws).Result(); err == nil {
			return int(n)
		}
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.active[ws])
}

func (g *FairShareGuard) addActive(ctx context.Context, ws, rid string) {
	g.mu.Lock()
	if g.active[ws] == nil {
		g.active[ws] = map[string]struct{}{}
	}
	g.active[ws][rid] = struct{}{}
	g.runToWS[rid] = ws
	g.mu.Unlock()
	if g.rdb != nil {
		pipe := g.rdb.Pipeline()
		pipe.SAdd(ctx, fairShareRedisPrefix+ws, rid)
		pipe.Expire(ctx, fairShareRedisPrefix+ws, fairShareSafetyTTL)
		_, _ = pipe.Exec(ctx)
	}
}
