package budget

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Two accountants on one database are two gateways.
func TestPostgresTaskBudgetTwoGatewaysChargeARunOnce(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	clean := func() {
		_, _ = pool.Exec(ctx, `DELETE FROM task_budget WHERE task_id = 'tsk_two_gw'`)
		_, _ = pool.Exec(ctx, `DELETE FROM shared_claims WHERE key LIKE 'charge:run_two_gw%'`)
	}
	clean()
	defer clean()

	b := NewPostgresTaskBudgetWithPool(pool)
	b.SetLimit("tsk_two_gw", 100_000)
	rate := RuntimeRate{TenthsPerHour: 1000}
	now := time.Now()
	for range 2 {
		// The second gateway gets the last event again because the first one
		// stopped before it said that it was done. It saw nothing before.
		NewRunAccountant(b, rate).Observe(RunEvent{RunID: "run_two_gw_1", TaskID: "tsk_two_gw", Type: "completed", CostUSD: 0.5, StartedAt: now.Add(-time.Hour), OccurredAt: now})
	}
	if got := b.Spent("tsk_two_gw"); got != 1500 {
		t.Fatalf("spent %d, want 500 for the model and 1000 for an hour", got)
	}
	if ms, tenths := b.RuntimeTotals("tsk_two_gw"); ms != 3_600_000 || tenths != 1000 {
		t.Fatalf("runtime %d ms, %d tenths", ms, tenths)
	}
}
