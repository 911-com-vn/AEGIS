// tests/integration/f18_migration_test.go — F18 migration 0019 contract
// (R7/R16/R24): single transaction, five tables, scorer result constraints,
// and live CHECK/unique-index enforcement on a disposable schema.
package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestF18Migration0019StaticContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("../../db/migrations/0019_scorers_benchmarks.sql"))
	if err != nil {
		t.Fatalf("read 0019: %v", err)
	}
	sql := string(raw)
	for _, want := range []string{
		"BEGIN;", "COMMIT;",
		"CREATE TABLE IF NOT EXISTS scorer_results",
		"CREATE TABLE IF NOT EXISTS benchmark_suites",
		"CREATE TABLE IF NOT EXISTS benchmark_tasks",
		"CREATE TABLE IF NOT EXISTS benchmark_runs",
		"CREATE TABLE IF NOT EXISTS benchmark_trials",
		"CONSTRAINT scorer_results_result_shape CHECK",
		"CREATE UNIQUE INDEX IF NOT EXISTS scorer_results_dedupe_uq ON scorer_results (dedupe_key)",
		"budget_task_id          TEXT NOT NULL CHECK (budget_task_id LIKE 'scor:%')",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("0019 missing %q", want)
		}
	}
}

func TestF18Migration0019LiveConstraints(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		dsn = os.Getenv("AEGIS_PG_DSN")
	}
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG or AEGIS_PG_DSN to run")
	}
	ctx := context.Background()
	const schema = "aegis_f18_migration_test"
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if _, err := pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE"); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+schema+" CASCADE") })
	raw, err := os.ReadFile(filepath.Join("../../db/migrations/0019_scorers_benchmarks.sql"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(raw)); err != nil {
		t.Fatalf("apply 0019: %v", err)
	}
	// succeeded row requires classification/score/passed; failed status rejects them.
	_, err = pool.Exec(ctx, `
		INSERT INTO scorer_results (id, workspace_id, factory_id, definition_snapshot_id,
		    scorer_slug, scorer_sha256, target_kind, subject_kind, subject_id,
		    status, budget_task_id, dedupe_key)
		VALUES ('scor_00000000000000000000000001','ws_1','fac_1','fdef_1','test_quality',
		    repeat('a',64),'task','run','run_1','succeeded','scor:tsk_1','dedupe-1')`)
	if err == nil || !strings.Contains(err.Error(), "scorer_results_result_shape") {
		t.Fatalf("expected result_shape CHECK failure, got %v", err)
	}
	// Valid failed row inserts, and duplicate dedupe_key is rejected.
	_, err = pool.Exec(ctx, `
		INSERT INTO scorer_results (id, workspace_id, factory_id, definition_snapshot_id,
		    scorer_slug, scorer_sha256, target_kind, subject_kind, subject_id,
		    status, budget_task_id, dedupe_key)
		VALUES ('scor_00000000000000000000000002','ws_1','fac_1','fdef_1','test_quality',
		    repeat('a',64),'task','run','run_1','unknown','scor:tsk_1','dedupe-2')`)
	if err != nil {
		t.Fatalf("insert unknown scorer_result: %v", err)
	}
	_, err = pool.Exec(ctx, `
		INSERT INTO scorer_results (id, workspace_id, factory_id, definition_snapshot_id,
		    scorer_slug, scorer_sha256, target_kind, subject_kind, subject_id,
		    status, budget_task_id, dedupe_key)
		VALUES ('scor_00000000000000000000000003','ws_1','fac_1','fdef_1','test_quality',
		    repeat('a',64),'task','run','run_1','unknown','scor:tsk_1','dedupe-2')`)
	if err == nil || !strings.Contains(err.Error(), "scorer_results_dedupe_uq") {
		t.Fatalf("expected dedupe unique violation, got %v", err)
	}
}
