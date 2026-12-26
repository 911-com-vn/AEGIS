package main

import (
	"context"
	"log"
	"time"

	"github.com/aegis/aegis/internal/factory/spendlimit"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/jackc/pgx/v5"
)

type spendPool struct {
	WorkspaceID, DeptID, Period string
	LimitUSD                    float64
}

// reportPools publishes how much of each shared pool is spent. Workspaces
// without a shared limit have no ratio. On an error the last values stay.
func (s *factorySpend) reportPools(ctx context.Context, ops metrics.Ops) error {
	rows, err := s.pool.Query(ctx, `SELECT workspace_id, dept_id, period, shared_limit_usd::float8
		FROM spend_pools WHERE shared_limit_usd > 0`)
	if err != nil {
		return err
	}
	pools, err := pgx.CollectRows(rows, pgx.RowToStructByPos[spendPool])
	if err != nil {
		return err
	}
	ratios := make([]float64, len(pools))
	for i, p := range pools {
		key := spendlimit.PeriodKey(p.Period, time.Now())
		spent, err := s.checker.Store.SpentSumTenths(ctx, spendlimit.PoolPattern(p.WorkspaceID, key))
		if err != nil {
			return err
		}
		ratios[i] = float64(spent) / 1000 / p.LimitUSD
	}
	ops.BudgetConsumed.Reset()
	for i, p := range pools {
		ops.BudgetConsumed.WithLabelValues(p.WorkspaceID, p.DeptID).Set(ratios[i])
	}
	return nil
}

func (s *factorySpend) runPoolReport(ctx context.Context, ops metrics.Ops) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		qctx, cancel := context.WithTimeout(ctx, 15*time.Second)
		if err := s.reportPools(qctx, ops); err != nil && ctx.Err() == nil {
			log.Printf("gatewayd: spend pool metrics: %v", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
