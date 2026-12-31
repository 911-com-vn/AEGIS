package main

import (
	"context"
	"strings"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/redis/go-redis/v9"
)

// wireAutomationSafetyObserver wraps the RunObserver chain so terminal events
// for automation runs (TaskID = "auto:<id>") track consecutive failures and
// auto-pause runaway or quota-exhausted automations (WS2).
func wireAutomationSafetyObserver(next budget.RunObserver, store automation.AutomationStore, ledger audit.Ledger) budget.RunObserver {
	return automation.NewAutoPauseObserver(next, store, ledger, automation.AutoPauseConfigFromEnv())
}

// buildAutomationTickOptions wires overlap prevention (using RunStore) and a
// distributed Redis sliding-window hourly fire cap (fallback in-memory).
func buildAutomationTickOptions(redisAddr string, runStore cluster.RunStore, extra ...automation.TickOption) ([]automation.TickOption, func()) {
	var rdb *redis.Client
	cleanup := func() {}
	if strings.TrimSpace(redisAddr) != "" {
		rdb = redis.NewClient(&redis.Options{Addr: redisAddr})
		cleanup = func() { _ = rdb.Close() }
	}
	limiter := automation.NewSlidingWindowLimiter(rdb, "aegis:auto:fire:")
	opts := []automation.TickOption{
		automation.WithHourlyFireLimiter(limiter, automation.MaxFiresPerHourFromEnv()),
	}
	if runStore != nil {
		opts = append(opts, automation.WithRunActiveChecker(func(_ context.Context, runID string) bool {
			status, ok := runStore.Get(runID)
			if !ok {
				return false
			}
			return status == cluster.RunQueued || status == cluster.RunRunning
		}))
	}
	opts = append(opts, extra...)
	return opts, cleanup
}
