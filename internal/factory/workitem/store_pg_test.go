package workitem

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMigration0017Static(t *testing.T) {
	migPath := filepath.Join("..", "..", "..", "db", "migrations", "0017_work_items.sql")
	raw, err := os.ReadFile(migPath)
	if err != nil {
		t.Fatalf("read migration 0017: %v", err)
	}
	sql := string(raw)

	// Must define all 6 canonical tables.
	tables := []string{
		"CREATE TABLE IF NOT EXISTS work_items",
		"CREATE TABLE IF NOT EXISTS stage_runs",
		"CREATE TABLE IF NOT EXISTS work_item_events",
		"CREATE TABLE IF NOT EXISTS work_item_messages",
		"CREATE TABLE IF NOT EXISTS gate_decisions",
		"CREATE TABLE IF NOT EXISTS decision_evidence",
	}
	for _, tbl := range tables {
		if !strings.Contains(sql, tbl) {
			t.Errorf("migration missing table declaration: %q", tbl)
		}
	}

	// Required CHECK constraints, unique indexes, and FK policy.
	checks := []string{
		"work_items_idem_uq",
		"stage_runs_one_live_uq",
		"gate_decisions_active_uq",
		"UNIQUE (work_item_id, seq)",
		"UNIQUE (stage_run_id, gate, attempt)",
		"ON DELETE RESTRICT",
		"'queued','running','awaiting_gate','awaiting_human','blocked','done','cancelled','failed'",
		"^wi_[0-9A-HJKMNP-TV-Z]{26}$",
		"^stgr_[0-9A-HJKMNP-TV-Z]{26}$",
		"^gate_[0-9A-HJKMNP-TV-Z]{26}$",
		"^dev_[0-9A-HJKMNP-TV-Z]{26}$",
		"^run_[0-9A-HJKMNP-TV-Z]{26}$",
		"^tsk_[0-9A-HJKMNP-TV-Z]{26}$",
	}
	for _, c := range checks {
		if !strings.Contains(sql, c) {
			t.Errorf("migration missing required constraint/index: %q", c)
		}
	}

	// Must not introduce hard FKs to F15 tables (factories / factory_definitions).
	if strings.Contains(sql, "REFERENCES factories") || strings.Contains(sql, "REFERENCES factory_definitions") {
		t.Errorf("migration must not add hard FK to F15 tables")
	}

	// Must be up-only (no DROP TABLE).
	if strings.Contains(strings.ToUpper(sql), "DROP TABLE") {
		t.Errorf("migration must be up-only (no DROP TABLE)")
	}
}

func TestWorkItemULIDAndCursorHelpers(t *testing.T) {
	seen := make(map[string]bool)
	checks := []struct {
		name string
		gen  func() (string, error)
		re   interface{ MatchString(string) bool }
	}{
		{"wi", NewWorkItemID, wiIDRe},
		{"stgr", NewStageRunID, stgrIDRe},
		{"gate", NewGateDecisionID, gateIDRe},
		{"dev", NewEvidenceID, devIDRe},
		{"run", NewRunID, runIDRe},
		{"tsk", NewTaskID, tskIDRe},
	}
	for _, c := range checks {
		for i := 0; i < 8; i++ {
			id, err := c.gen()
			if err != nil {
				t.Fatalf("%s gen: %v", c.name, err)
			}
			if !c.re.MatchString(id) {
				t.Fatalf("%s invalid format: %q", c.name, id)
			}
			if seen[id] {
				t.Fatalf("%s duplicate id: %q", c.name, id)
			}
			seen[id] = true
		}
	}

	wiID, _ := NewWorkItemID()
	ts := time.Now().UTC().Truncate(time.Nanosecond)
	cur := encodeWorkItemCursor(ts, wiID)
	gotTS, gotID, err := decodeWorkItemCursor(cur)
	if err != nil {
		t.Fatalf("decodeWorkItemCursor: %v", err)
	}
	if !gotTS.Equal(ts) || gotID != wiID {
		t.Fatalf("cursor mismatch: got (%v, %s), want (%v, %s)", gotTS, gotID, ts, wiID)
	}
}

func TestPostgresWorkItemStoreIntegration(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		dsn = os.Getenv("AEGIS_PG_DSN")
	}
	if dsn == "" {
		t.Skip("skipping Postgres integration test: AEGIS_TEST_PG / AEGIS_PG_DSN not set")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("pgxpool.New: %v", err)
	}
	defer pool.Close()

	store := NewPostgresStore(pool)
	tx, err := store.BeginTx(ctx)
	if err != nil {
		t.Fatalf("BeginTx: %v", err)
	}
	defer tx.Rollback(ctx)
	txCtx := WithTx(ctx, tx)

	wi, replayed, err := store.CreateIdempotent(txCtx, WorkItem{
		FactoryID:            "fac_01J00000000000000000000000",
		WorkspaceID:          "ws_test",
		DefinitionSnapshotID: "fdef_01J00000000000000000000000",
		Source:               "api",
		IdempotencyKey:       "idem-1",
		Title:                "Test item",
		Body:                 "Body",
		CreatedBy:            "usr_test",
	})
	if err != nil || replayed {
		t.Fatalf("CreateIdempotent first: err=%v replayed=%v", err, replayed)
	}

	dup, replayed, err := store.CreateIdempotent(txCtx, WorkItem{
		FactoryID:            wi.FactoryID,
		WorkspaceID:          wi.WorkspaceID,
		DefinitionSnapshotID: wi.DefinitionSnapshotID,
		Source:               "api",
		IdempotencyKey:       "idem-1",
		Title:                "Duplicate",
		Body:                 "Duplicate",
		CreatedBy:            "usr_test",
	})
	if err != nil || !replayed || dup.ID != wi.ID {
		t.Fatalf("CreateIdempotent replay: err=%v replayed=%v id=%s want=%s", err, replayed, dup.ID, wi.ID)
	}

	ev, err := store.AppendEvent(WithWorkItemID(txCtx, wi.ID), Event{
		Type:      "work_item.created",
		ActorType: "human",
		ActorID:   "usr_test",
		Payload:   map[string]any{"ok": true},
	})
	if err != nil || ev.Seq != 1 {
		t.Fatalf("AppendEvent: err=%v seq=%d", err, ev.Seq)
	}

	cands, err := store.TickCandidates(txCtx, 10)
	if err != nil || len(cands) == 0 {
		t.Fatalf("TickCandidates: err=%v len=%d", err, len(cands))
	}
	// Items that nothing changes must not keep the others out of every batch.
	// Pick a guaranteed-distinct Crockford base32 last char so generated IDs
	// never collide with wi.ID (fixes deterministic SQLSTATE 23505 flake).
	if _, err := tx.Exec(ctx, `INSERT INTO work_items SELECT (jsonb_populate_record(w, jsonb_build_object('id', left(w.id, -1) || CASE WHEN right(w.id, 1) ~ '[0-9]' THEN substr('ABCDEFGH', g, 1) ELSE g::text END, 'idempotency_key', NULL))).*
		FROM work_items w, generate_series(1, 7) g WHERE w.id = $1`, wi.ID); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var active int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM work_items WHERE state IN ('queued','running','awaiting_gate')`).Scan(&active); err != nil {
		t.Fatal(err)
	}
	for range active/3 + 1 {
		batch, err := store.TickCandidates(txCtx, 3)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range batch {
			seen[c.ID] = true
		}
	}
	if len(seen) != active {
		t.Fatalf("%d of %d active items had a turn", len(seen), active)
	}

	// ---- subject stage run and branch claims (migration 0028) ----
	if _, err := tx.Exec(ctx, "SAVEPOINT claims"); err != nil {
		t.Fatalf("savepoint: %v", err)
	}
	if err := store.ClaimBranch(txCtx, "Acme/App", "feature/x", wi.ID); err != nil {
		t.Fatalf("claim: %v", err)
	}
	if err := store.ClaimBranch(txCtx, "acme/app", "feature/x", wi.ID); err != nil {
		t.Fatalf("claiming your own branch again: %v", err)
	}
	other, _, err := store.CreateIdempotent(txCtx, WorkItem{
		FactoryID: wi.FactoryID, WorkspaceID: wi.WorkspaceID, DefinitionSnapshotID: wi.DefinitionSnapshotID,
		Source: "api", Title: "Other", Body: "Other", CreatedBy: "usr_test",
	})
	if err != nil {
		t.Fatalf("second work item: %v", err)
	}
	if err := store.ClaimBranch(txCtx, "acme/app", "feature/x", other.ID); err == nil {
		t.Fatal("another work item took a claimed branch")
	}
	if err := store.ReleaseBranches(txCtx, wi.ID); err != nil {
		t.Fatalf("release: %v", err)
	}
	if err := store.ClaimBranch(txCtx, "acme/app", "feature/x", other.ID); err != nil {
		t.Fatalf("claim after release: %v", err)
	}
	runs, err := store.ListStageRuns(txCtx, wi.ID)
	if err != nil {
		t.Fatalf("ListStageRuns: %v (%d)", err, len(runs))
	}
}
