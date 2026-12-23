package eval

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func migrationPath(t *testing.T) string {
	t.Helper()
	p := filepath.Join("..", "..", "..", "db", "migrations", "0019_scorers_benchmarks.sql")
	abs, err := filepath.Abs(p)
	if err != nil {
		t.Fatalf("abs: %v", err)
	}
	return abs
}

func TestMigration0019Static(t *testing.T) {
	b, err := os.ReadFile(migrationPath(t))
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	sql := string(b)
	for _, want := range []string{
		"BEGIN;", "COMMIT;",
		"CREATE TABLE IF NOT EXISTS scorer_results",
		"CREATE TABLE IF NOT EXISTS benchmark_suites",
		"CREATE TABLE IF NOT EXISTS benchmark_tasks",
		"CREATE TABLE IF NOT EXISTS benchmark_runs",
		"CREATE TABLE IF NOT EXISTS benchmark_trials",
		"CONSTRAINT scorer_results_result_shape CHECK",
		"budget_task_id          TEXT NOT NULL CHECK (budget_task_id LIKE 'scor:%')",
		"CREATE UNIQUE INDEX IF NOT EXISTS scorer_results_dedupe_uq",
		"CREATE UNIQUE INDEX IF NOT EXISTS scorer_results_current_uq",
		"CREATE UNIQUE INDEX IF NOT EXISTS benchmark_runs_idem_uq",
		"UNIQUE (benchmark_run_id, task_id, configuration_name, repetition)",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("0019 missing %q", want)
		}
	}
	// Crockford 26 ULID checks on all 5 prefixes; no cross-FK to F15-F17 tables.
	for _, prefix := range []string{"scor_", "bench_", "btask_", "brun_", "trial_"} {
		re := regexp.MustCompile(`CHECK \(id ~ '\^` + prefix + `\[0-9A-HJKMNP-TV-Z\]\{26\}\$'\)`)
		if !re.MatchString(sql) {
			t.Errorf("0019 missing ULID CHECK for %s", prefix)
		}
	}
	for _, forbidden := range []string{
		"REFERENCES factories", "REFERENCES factory_definitions",
		"REFERENCES work_items", "REFERENCES stage_runs", "REFERENCES worker_snapshots",
		"ALTER TABLE", "DROP TABLE",
	} {
		if strings.Contains(sql, forbidden) {
			t.Errorf("0019 must not contain %q", forbidden)
		}
	}
	if n := strings.Count(sql, "CREATE TABLE"); n != 5 {
		t.Errorf("expected 5 CREATE TABLE, got %d", n)
	}
	if n := strings.Count(sql, "BEGIN;"); n != 1 {
		t.Errorf("expected 1 BEGIN, got %d", n)
	}
}

// TestMigration0019Postgres applies 0019 inside a disposable schema when a real
// Postgres DSN is supplied via AEGIS_TEST_PG or AEGIS_PG_DSN. Skips otherwise.
func TestMigration0019Postgres(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		dsn = os.Getenv("AEGIS_PG_DSN")
	}
	if dsn == "" {
		t.Skip("AEGIS_TEST_PG/AEGIS_PG_DSN not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	defer pool.Close()
	schema := "f18_mig_test"
	if _, err := pool.Exec(ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE; CREATE SCHEMA `+schema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	defer func() { _, _ = pool.Exec(ctx, `DROP SCHEMA IF EXISTS `+schema+` CASCADE`) }()
	b, err := os.ReadFile(migrationPath(t))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "SET search_path TO "+schema); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, string(b)); err != nil {
		t.Fatalf("apply 0019: %v", err)
	}
	var tables int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM information_schema.tables WHERE table_schema=$1`, schema).Scan(&tables); err != nil {
		t.Fatal(err)
	}
	if tables != 5 {
		t.Fatalf("expected 5 tables in %s, got %d", schema, tables)
	}
	// Invariant: succeeded requires label/score/passed.
	_, err = pool.Exec(ctx, `INSERT INTO scorer_results (id, workspace_id, factory_id,
		definition_snapshot_id, scorer_slug, scorer_sha256, target_kind, subject_kind,
		subject_id, status, budget_task_id, dedupe_key)
		VALUES ('scor_01ARZ3NDEKTSV4RRFFQ69G5FAV','ws_1','fac_1','fdef_1','q',
		repeat('a',64),'stage','run','run_1','succeeded','scor:wi_1','dk_1')`)
	if err == nil {
		t.Error("expected scorer_results_result_shape CHECK to reject succeeded without label/score/passed")
	}
}
