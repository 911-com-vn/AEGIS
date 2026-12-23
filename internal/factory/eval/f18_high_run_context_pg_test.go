package eval

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// F18-F3 production wiring: the resolver must bind run_id to the real F16
// work_items/stage_runs owner and verified terminal state.

const f18HighULID = "01JZZZZZZZZZZZZZZZZZZZZZZZ"

func f18HighRunCtxPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := strings.TrimSpace(os.Getenv("AEGIS_TEST_PG"))
	if dsn == "" {
		dsn = strings.TrimSpace(os.Getenv("AEGIS_PG_DSN"))
	}
	if dsn == "" {
		t.Skip("no PostgreSQL; set AEGIS_TEST_PG or AEGIS_PG_DSN")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestF18HighPostgresRunContextResolver(t *testing.T) {
	pool := f18HighRunCtxPool(t)
	ctx := context.Background()
	wiID := "wi_" + f18HighULID
	runID := "run_" + f18HighULID
	stgrID := "stgr_" + f18HighULID
	tskID := "tsk_" + f18HighULID
	ws := "ws_f18_high_runctx"
	fac := "fac_" + f18HighULID

	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, "DELETE FROM stage_runs WHERE run_id = $1", runID)
		_, _ = pool.Exec(ctx, "DELETE FROM work_items WHERE id = $1", wiID)
	})
	if _, err := pool.Exec(ctx,
		`INSERT INTO work_items (id, factory_id, workspace_id, definition_snapshot_id, source, state, title, body, budget_task_id, created_by)
		 VALUES ($1, $2, $3, 'fdef_' || $4, 'api', 'done', 'f18 high', 'body', $5, 'usr_test')`,
		wiID, fac, ws, f18HighULID, tskID); err != nil {
		t.Fatalf("insert work_items: %v", err)
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO stage_runs (id, work_item_id, stage, kind, worker, run_id, task_id, state, output_text, output_json)
		 VALUES ($1, $2, 'code', 'stage', 'claude', $3, $4, 'completed', 'verified output', '{"ok":true}'::jsonb)`,
		stgrID, wiID, runID, tskID); err != nil {
		t.Fatalf("insert stage_runs: %v", err)
	}

	res := NewPostgresRunContextResolver(pool)
	rc, err := res.ResolveRun(ctx, runID)
	if err != nil {
		t.Fatalf("ResolveRun: %v", err)
	}
	if rc.RunID != runID || rc.WorkspaceID != ws || rc.FactoryID != fac || rc.WorkItemID != wiID ||
		rc.StageRunID != stgrID || rc.WorkerSlug != "claude" || !IsTerminalRunState(rc.State) ||
		rc.OutputText != "verified output" || rc.OutputJSON["ok"] != true {
		t.Fatalf("unexpected RunContext: %+v", rc)
	}
	if _, err := res.ResolveRun(ctx, "run_unknown_high"); err != ErrNotFound {
		t.Fatalf("unknown run: got %v, want ErrNotFound", err)
	}
	if _, err := NewPostgresRunContextResolver(nil).ResolveRun(ctx, runID); err != ErrNotFound {
		t.Fatalf("nil pool: got %v, want ErrNotFound", err)
	}
}
