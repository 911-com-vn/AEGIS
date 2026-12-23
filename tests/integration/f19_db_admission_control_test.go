// tests/integration/f19_db_admission_control_test.go — enforces R32 (D19.10).
//
// Static + in-memory always-on assertions for the 0020 migration shape,
// admission cap (AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT, default 20) and
// SET LOCAL session attribution. A live PostgreSQL check runs only when
// AEGIS_TEST_PG / AEGIS_PG_DSN is set and verifies that the SET LOCAL
// statements really populate application_name and aegis.authority_chain and
// that the 0020 constraints/unique indexes behave on a throwaway schema.
package integration

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const f19MigrationPath = "../../db/migrations/0020_automation_triggers.sql"

func TestF19Migration0020StaticContract(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join(f19MigrationPath))
	if err != nil {
		t.Fatalf("read 0020: %v", err)
	}
	sql := string(raw)
	for _, want := range []string{
		"BEGIN;", "COMMIT;",
		"ADD COLUMN IF NOT EXISTS factory_id",
		"ADD COLUMN IF NOT EXISTS trigger_index",
		"ADD COLUMN IF NOT EXISTS trigger_spec",
		"ADD CONSTRAINT automations_factory_fk",
		"ADD CONSTRAINT automations_definition_fk",
		"CHECK (trigger_kind IN ('interval','cron','event','webhook'))",
		"CREATE UNIQUE INDEX IF NOT EXISTS automations_factory_name_trigger_uidx",
		"CREATE TABLE IF NOT EXISTS integration_deliveries",
		"UNIQUE (source, delivery_id)",
		"CREATE TABLE IF NOT EXISTS integration_replies",
		"UNIQUE (dedupe_key)",
	} {
		if !strings.Contains(sql, want) {
			t.Errorf("0020 missing %q", want)
		}
	}
	// R7: 0015 must never be edited by F19.
	old, err := os.ReadFile(filepath.Join("../../db/migrations/0015_automations.sql"))
	if err != nil || strings.Contains(string(old), "factory_id") {
		t.Fatal("0015_automations.sql must stay untouched (R7)")
	}
}

func TestF19AdmissionCapAndSessionAttribution(t *testing.T) {
	admission := integration.NewAdmission(2, 2500*time.Millisecond)
	release1, err := admission.Acquire(context.Background(), "ws-acme")
	if err != nil {
		t.Fatal(err)
	}
	release2, err := admission.Acquire(context.Background(), "ws-acme")
	if err != nil {
		t.Fatal(err)
	}
	_, err = admission.Acquire(context.Background(), "ws-acme")
	if !errors.Is(err, integration.ErrAdmissionThrottled) {
		t.Fatalf("expected ErrAdmissionThrottled at cap=2, got %v", err)
	}
	if admission.InFlight() != 2 || admission.ThrottledCount() != 1 {
		t.Fatalf("inflight=%d throttled=%d", admission.InFlight(), admission.ThrottledCount())
	}
	release1()
	release2()
	if admission.InFlight() != 0 {
		t.Fatal("semaphore leaked slots")
	}
	stmts := admission.SessionStatements("github", "dlv_f19_1", `["usr_alice"]`)
	want := []string{
		"SET LOCAL application_name = 'aegis:f19:github:dlv_f19_1'",
		`SET LOCAL aegis.authority_chain = '["usr_alice"]'`,
		"SET LOCAL statement_timeout = 2500",
	}
	if len(stmts) != len(want) {
		t.Fatalf("statements=%v", stmts)
	}
	for i := range want {
		if stmts[i] != want[i] {
			t.Errorf("stmt[%d]=%q want %q", i, stmts[i], want[i])
		}
	}
	// Injection attempt through source/is cannot break out of SET LOCAL quoting.
	evil := admission.SessionStatements("evil'; DROP TABLE automations; --", "id", `["usr_alice"]`)
	if strings.Count(evil[0], "'") != 2 {
		t.Fatalf("unsafe quoting: %q", evil[0])
	}
}

// TestF19PostgresAdmissionAndDeliveryIdempotency requires a live Postgres.
// It applies 0015/0016/0017/0020 into a throwaway schema and exercises the
// SET LOCAL attribution + UNIQUE (source, delivery_id) semantics.
func TestF19PostgresAdmissionAndDeliveryIdempotency(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		dsn = os.Getenv("AEGIS_PG_DSN")
	}
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG or AEGIS_PG_DSN to run")
	}
	ctx := context.Background()
	const schema = "aegis_f19_admission_test"
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	// Every pooled connection must use the disposable schema, not just one.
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
	for _, name := range []string{
		"0012_task_budget.sql", "0013_budget_runtime.sql", "0015_automations.sql", "0016_factories.sql", "0017_work_items.sql", "0020_automation_triggers.sql", "0021_self_improvement.sql", "0022_f17_f20_zite_deltas.sql",
	} {
		raw, err := os.ReadFile(filepath.Join("../../db/migrations", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if _, err := pool.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	// Verify SET LOCAL attribution on a real transaction.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	ad := integration.NewAdmission(20, 5000*time.Millisecond)
	for _, stmt := range ad.SessionStatements("github", "dlv_f19_1", `["usr_alice"]`) {
		// Custom GUCs must be accepted by PostgreSQL (two-part placeholder).
		if _, err := tx.Exec(ctx, stmt); err != nil {
			t.Fatalf("SET LOCAL %q: %v", stmt, err)
		}
	}
	var appName, chain string
	if err := tx.QueryRow(ctx, "SELECT current_setting('application_name'), current_setting('aegis.authority_chain')").Scan(&appName, &chain); err != nil {
		t.Fatalf("readback settings: %v", err)
	}
	if appName != "aegis:f19:github:dlv_f19_1" || strings.Trim(chain, "[]\"") != "usr_alice" {
		t.Fatalf("session attribution mismatch: app=%q chain=%q", appName, chain)
	}
	// 0020 unique delivery + idempotent insert inside attributed tx.
	store := integration.NewPostgresDeliveryStore(pool)
	d := integration.Delivery{
		ID: "dlv_f19_pg_1", Source: "github", DeliveryID: "ext-1",
		SignatureOK: true, PayloadSHA256: "abc", Payload: []byte(`{"action":"opened"}`),
	}
	if _, fresh, err := store.InsertIdempotentAttributed(ctx, ad, "github", "ext-1", `["usr_alice"]`, d); err != nil || !fresh {
		t.Fatalf("insert: fresh=%v err=%v", fresh, err)
	}
	if _, fresh, err := store.InsertIdempotent(ctx, d); err != nil || fresh {
		t.Fatalf("duplicate insert: fresh=%v err=%v", fresh, err)
	}
	var rows int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM integration_deliveries WHERE source='github' AND delivery_id='ext-1'").Scan(&rows); err != nil || rows != 1 {
		t.Fatalf("expected 1 delivery row, got %d err=%v", rows, err)
	}
	_ = pgx.ErrNoRows
}
