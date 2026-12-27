package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

func TestReportPools(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	ws := "ws_pool_" + time.Now().Format("150405.000000")
	// Count any pre-existing shared pools in the shared test DB so unrelated
	// fixtures never make this assertion flaky, and always clean up our rows.
	var baseline int
	if err := pool.QueryRow(ctx, `SELECT COUNT(*) FROM spend_pools WHERE shared_limit_usd > 0`).Scan(&baseline); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM spend_pools WHERE workspace_id LIKE $1 || '%'`, ws)
	})
	if _, err := pool.Exec(ctx, `INSERT INTO spend_pools (workspace_id, dept_id, shared_limit_usd, default_limit_usd)
		VALUES ($1, 'dpt_x', 10, 100), ($1 || '_none', '', 0, 5)`, ws); err != nil {
		t.Fatal(err)
	}
	tb, err := budget.NewPostgresTaskBudget(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer tb.Close()
	s, ops := newFactorySpend(pool, tb), metrics.NewRegistry().Ops
	for _, who := range []string{"usr_a", "usr_b"} {
		if err := s.checker.Record(ctx, ws, who, 4.6); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.reportPools(ctx, ops); err != nil {
		t.Fatal(err)
	}
	if got := testutil.ToFloat64(ops.BudgetConsumed.WithLabelValues(ws, "dpt_x")); got < 0.919 || got > 0.921 {
		t.Errorf("ratio %v want 0.92", got)
	}
	if n := testutil.CollectAndCount(ops.BudgetConsumed); n != baseline+1 {
		t.Errorf("%d series, want %d (baseline %d + only the workspace with a shared limit)", n, baseline+1, baseline)
	}
}
