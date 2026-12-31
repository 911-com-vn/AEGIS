package main

import (
	"context"
	"log"
	"os"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultRetentionSweepInterval = 1 * time.Hour
	retentionAdvisoryLockKey      = "aegis_retention_sweeper"
)

// retentionSweepIntervalFromEnv parses AEGIS_RETENTION_SWEEP_INTERVAL (e.g.
// "1h", "30m", or "0" to disable scheduled sweeps).
func retentionSweepIntervalFromEnv() time.Duration {
	raw, ok := os.LookupEnv("AEGIS_RETENTION_SWEEP_INTERVAL")
	if !ok || strings.TrimSpace(raw) == "" {
		return defaultRetentionSweepInterval
	}
	raw = strings.TrimSpace(raw)
	if raw == "0" || strings.EqualFold(raw, "off") || strings.EqualFold(raw, "false") {
		return 0
	}
	if d, err := time.ParseDuration(raw); err == nil && d >= time.Minute {
		return d
	}
	return defaultRetentionSweepInterval
}

// startRetentionSweeper extracts and hardens the scheduled DB retention +
// curation loop with a pinned-connection PostgreSQL advisory lock so multi-
// instance HA gatewayd fleets never run overlapping table prunes (WS4).
func startRetentionSweeper(
	ctx context.Context,
	opsPool *pgxpool.Pool,
	opsDB *router.OpsPGStore,
	curateFn func(context.Context, *pgxpool.Pool, time.Time),
) {
	if opsDB == nil {
		return
	}
	interval := retentionSweepIntervalFromEnv()
	if interval <= 0 {
		log.Printf("aegis-gateway: scheduled retention sweeper disabled (AEGIS_RETENTION_SWEEP_INTERVAL=0)")
		return
	}
	go func() {
		runOnce := func(phase string, now time.Time) {
			runRetentionPassWithLock(ctx, opsPool, opsDB, curateFn, phase, now)
		}
		runOnce("initial", time.Now().UTC())
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-t.C:
				runOnce("scheduled", now.UTC())
			}
		}
	}()
}

// runRetentionPassWithLock acquires a dedicated pooled connection, takes a
// session-scoped pg_try_advisory_lock on that pinned connection, executes
// RunRetentionPrune + curateFn, and always unlocks before releasing the conn.
func runRetentionPassWithLock(
	ctx context.Context,
	opsPool *pgxpool.Pool,
	opsDB *router.OpsPGStore,
	curateFn func(context.Context, *pgxpool.Pool, time.Time),
	phase string,
	now time.Time,
) {
	if opsPool != nil {
		conn, err := opsPool.Acquire(ctx)
		if err != nil {
			log.Printf("aegis-gateway: %s retention sweeper acquire conn failed: %v", phase, err)
			return
		}
		defer conn.Release()

		var acquired bool
		if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, retentionAdvisoryLockKey).Scan(&acquired); err != nil {
			log.Printf("aegis-gateway: %s retention advisory lock failed: %v", phase, err)
			return
		}
		if !acquired {
			return // another gatewayd replica holds the sweep lock
		}
		defer func() {
			unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = conn.Exec(unlockCtx, `SELECT pg_advisory_unlock(hashtext($1))`, retentionAdvisoryLockKey)
		}()
	}

	if del, rerr := opsDB.RunRetentionPrune(ctx, now); rerr == nil {
		var total int64
		for table, n := range del {
			if n > 0 {
				total += n
				metrics.Default.RetentionPrunedRows.WithLabelValues(table).Add(float64(n))
			}
		}
		if total > 0 || phase == "initial" {
			log.Printf("aegis-gateway: %s retention prune complete (total=%d): %v", phase, total, del)
		}
	} else {
		log.Printf("aegis-gateway: %s retention prune error: %v", phase, rerr)
	}
	if curateFn != nil && opsPool != nil {
		curateFn(ctx, opsPool, now)
	}
}
