package integration

import (
	"context"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestSnapshotGCPlanOnPostgres needs a migrated database. It works on temporary
// copies of the tables, which hide the real ones from its only connection.
func TestSnapshotGCPlanOnPostgres(t *testing.T) {
	dsn := os.Getenv("AEGIS_PG_DSN")
	if dsn == "" {
		t.Skip("set AEGIS_PG_DSN to run")
	}
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	for _, table := range []string{"factories", "factory_definitions", "automations", "work_items", "scorer_results", "benchmark_runs"} {
		exec("CREATE TEMP TABLE " + table + " (LIKE public." + table + ")")
		// Only the columns that the query reads matter here.
		exec(`DO $$ DECLARE c record; BEGIN
			FOR c IN SELECT attname FROM pg_attribute WHERE attrelid = 'pg_temp.` + table + `'::regclass AND attnum > 0 AND attnotnull LOOP
				EXECUTE format('ALTER TABLE pg_temp.` + table + ` ALTER COLUMN %I DROP NOT NULL', c.attname);
			END LOOP; END $$`)
	}
	old := time.Now().Add(-90 * 24 * time.Hour)
	for seq := 1; seq <= 10; seq++ {
		applied := old
		if seq == 8 {
			applied = time.Now()
		}
		exec(`INSERT INTO factory_definitions (id, factory_id, workspace_id, seq, applied_at) VALUES ($1, 'fac_1', 'ws_1', $2, $3)`,
			fmt.Sprintf("d%d", seq), seq, applied)
	}
	exec(`INSERT INTO factories (id, definition_id) VALUES ('fac_1', 'd1')`)
	exec(`INSERT INTO automations (id, definition_snapshot_id) VALUES ('a', 'd2')`)
	exec(`INSERT INTO work_items (id, definition_snapshot_id, state) VALUES ('w1', 'd3', 'running'), ('w2', 'd4', 'done')`)
	exec(`INSERT INTO scorer_results (id, definition_snapshot_id) VALUES ('s', 'd5')`)
	exec(`INSERT INTO benchmark_runs (id, definition_snapshot_id) VALUES ('b', 'd6')`)

	got, err := definition.NewPostgresStore(pool).PlanSnapshotGC(ctx, 2, 30*24*time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	ids := []string{}
	for _, c := range got {
		ids = append(ids, c.ID)
	}
	// d1-d3, d5 and d6 are in use, d8 is recent, d9 and d10 are the newest two.
	if !slices.Equal(ids, []string{"d4", "d7"}) {
		t.Fatalf("candidates = %v", ids)
	}
}
