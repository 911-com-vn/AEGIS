package main

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/metrics"
	"github.com/aegis/aegis/internal/router"
	"github.com/jackc/pgx/v5/pgxpool"
)

// newFactoryDigestSource builds the Postgres-backed Morning Digest source (F20-Δ5).
func newFactoryDigestSource(pool *pgxpool.Pool) router.FactoryDigestSource {
	if pool == nil {
		return nil
	}
	return router.FactoryDigestSourceFunc(func(ctx context.Context, factoryID string, windowHours int) (metrics.MorningDigest, error) {
		return metrics.BuildMorningDigest(ctx, pool, factoryID, windowHours, time.Now().UTC())
	})
}

// factoryPauseCronOption returns a CronOption that skips firing cron
// automations belonging to a paused factory (F15-Δ1).
func factoryPauseCronOption(store router.FactoryStore) automation.CronOption {
	if store == nil {
		return automation.WithFactoryPauseChecker(nil)
	}
	return automation.WithFactoryPauseChecker(func(ctx context.Context, factoryID string) bool {
		f, err := store.GetFactory(ctx, factoryID)
		return err == nil && f.Paused
	})
}
