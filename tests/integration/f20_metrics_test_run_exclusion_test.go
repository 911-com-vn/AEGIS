// tests/integration/f20_metrics_test_run_exclusion_test.go — F19-Δ1/D19.11
// test-run isolation: production F20 metrics must exclude mode="test" manual
// fires (work_items.source_ref.is_test / integration_deliveries.is_test).
package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/metrics"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestF20MetricsExcludesF19TestRuns(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		dsn = os.Getenv("AEGIS_PG_DSN")
	}
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG or AEGIS_PG_DSN to run")
	}
	ctx := context.Background()
	const schema = "aegis_f20_test_run_metrics"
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
	for _, name := range []string{
		"0012_task_budget.sql", "0013_budget_runtime.sql", "0015_automations.sql",
		"0016_factories.sql", "0017_work_items.sql", "0019_scorers_benchmarks.sql",
		"0020_automation_triggers.sql", "0021_self_improvement.sql", "0022_f17_f20_zite_deltas.sql",
	} {
		raw, err := os.ReadFile(filepath.Join("../../db/migrations", name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		if _, err := pool.Exec(ctx, string(raw)); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}

	suffix := func(n string) string { return strings.Repeat("0", 25) + n }
	wiProd, wiTest := "wi_"+suffix("1"), "wi_"+suffix("2")
	tskProd, tskTest := "tsk_"+suffix("1"), "tsk_"+suffix("2")
	runProd, runTest := "run_"+suffix("1"), "run_"+suffix("2")
	stgrProd, stgrTest := "stgr_"+suffix("1"), "stgr_"+suffix("2")
	scorProd, scorTest := "scor_"+suffix("1"), "scor_"+suffix("2")
	from, to := f20Time("2026-12-01T00:00:00Z"), f20Time("2026-12-02T00:00:00Z")
	now := from.Add(time.Hour)
	factoryID := "fac_" + suffix("1")
	sha := strings.Repeat("a", 64)

	for _, wi := range []struct {
		id, taskID, srcRef string
	}{
		{wiProd, tskProd, `{}`},
		{wiTest, tskTest, `{"is_test":true,"mode":"test"}`},
	} {
		_, err := pool.Exec(ctx, `
			INSERT INTO work_items (id, factory_id, workspace_id, definition_snapshot_id, source,
			                        source_ref, title, body, state, budget_task_id, created_by)
			VALUES ($1,$2,'ws_1','fdef_1','automation',$3,'t','b','done',$4,'usr_1')`,
			wi.id, factoryID, wi.srcRef, wi.taskID)
		if err != nil {
			t.Fatalf("insert work_item %s: %v", wi.id, err)
		}
	}
	for _, bt := range []struct {
		taskID string
		spent  int64
	}{
		{tskProd, 10000},
		{tskTest, 99999},
		{"scor:" + tskProd, 2000},
		{"scor:" + tskTest, 88888},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO task_budget (task_id, limit_cents, spent_cents, updated_at)
			VALUES ($1, 1000000, $2, $3)`, bt.taskID, bt.spent, now); err != nil {
			t.Fatalf("insert task_budget %s: %v", bt.taskID, err)
		}
	}
	for _, sr := range []struct {
		id, wiID, runID, stgrID, taskID string
		passed                          bool
	}{
		{scorProd, wiProd, runProd, stgrProd, tskProd, true},
		{scorTest, wiTest, runTest, stgrTest, tskTest, false},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO stage_runs (id, work_item_id, stage, kind, worker, run_id, task_id, state)
			VALUES ($1,$2,'code','stage','w1',$3,$4,'completed')`, sr.stgrID, sr.wiID, sr.runID, sr.taskID); err != nil {
			t.Fatalf("insert stage_run %s: %v", sr.stgrID, err)
		}
		if _, err := pool.Exec(ctx, `
			INSERT INTO scorer_results (id, workspace_id, factory_id, definition_snapshot_id,
			                            scorer_slug, scorer_sha256, target_kind, work_item_id, run_id,
			                            subject_kind, subject_id, status, classification, score, passed,
			                            budget_task_id, dedupe_key, cost_tenths, completed_at)
			VALUES ($1,'ws_1',$2,'fdef_1','test_quality',$3,'task',$4,$5,'run',$5,'succeeded',
			        'pass',0.9,$6,'scor:'||$7,$1,0,$8)`,
			sr.id, factoryID, sha, sr.wiID, sr.runID, sr.passed, sr.wiID, now); err != nil {
			t.Fatalf("insert scorer_result %s: %v", sr.id, err)
		}
	}
	for _, d := range []struct {
		id, extID, repo string
		isTest          bool
	}{
		{"dlv_prod", "ext_prod", "acme/prod", false},
		{"dlv_test", "ext_test", "acme/test-only", true},
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO integration_deliveries (id, source, delivery_id, factory_id, signature_ok,
			                                    payload_sha256, payload, is_test)
			VALUES ($1,'github',$2,$3,TRUE,'abc',$4,$5)`,
			d.id, d.extID, factoryID, `{"repository":{"full_name":"`+d.repo+`"}}`, d.isTest); err != nil {
			t.Fatalf("insert delivery %s: %v", d.id, err)
		}
	}

	src := metrics.NewPostgresSource(pool)
	cfgOut, err := src.Config(ctx, factoryID)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfgOut.ReposWithWebhook) != 1 || cfgOut.ReposWithWebhook[0] != "acme/prod" {
		t.Fatalf("test delivery leaked into webhook coverage: %v", cfgOut.ReposWithWebhook)
	}
	data, err := src.Load(ctx, factoryID, from, to)
	if err != nil {
		t.Fatal(err)
	}
	has := func(xs []string, want string) bool {
		for _, x := range xs {
			if x == want {
				return true
			}
		}
		return false
	}
	var spendIDs []string
	for _, ts := range data.TaskSpend {
		spendIDs = append(spendIDs, ts.TaskID)
	}
	for _, id := range []string{tskTest, "scor:" + tskTest} {
		if has(spendIDs, id) {
			t.Fatalf("test task %s leaked into metrics spend", id)
		}
	}
	if !has(spendIDs, tskProd) {
		t.Fatalf("prod task %s missing from metrics spend: %v", tskProd, spendIDs)
	}
	if len(data.WorkItems) != 1 || data.WorkItems[0].ID != wiProd {
		t.Fatalf("work items = %+v, want only %s", data.WorkItems, wiProd)
	}
	if len(data.StageRuns) != 1 || data.StageRuns[0].WorkItemID != wiProd {
		t.Fatalf("stage runs = %+v, want only prod", data.StageRuns)
	}
	if len(data.ScorerResults) != 1 || data.ScorerResults[0].ID != scorProd {
		t.Fatalf("scorer results = %+v, want only %s", data.ScorerResults, scorProd)
	}
}
