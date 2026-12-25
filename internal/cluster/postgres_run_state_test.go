package cluster

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// These tests need a real Postgres: set AEGIS_TEST_PG=postgres://... to run.
//
// They cover the durable store specifically, because the in-memory one cannot
// demonstrate the property that matters: surviving a restart. That is checked
// by opening a SECOND store over the same database - a fresh process would see
// exactly what the second handle sees.

func newTestPgStore(t *testing.T) (*PostgresRunStore, string) {
	t.Helper()
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	s, err := NewPostgresRunStore(context.Background(), dsn)
	if err != nil {
		t.Fatalf("NewPostgresRunStore: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, dsn
}

func cleanupRuns(t *testing.T, dsn, taskPrefix string) {
	t.Helper()
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer func() { _ = db.Close(ctx) }()
	if _, err := db.Exec(ctx, "DELETE FROM run_state WHERE task_id LIKE $1", taskPrefix+"%"); err != nil {
		t.Fatalf("cleanup: %v", err)
	}
}

func TestPostgresRunStoreRoundTrip(t *testing.T) {
	s, dsn := newTestPgStore(t)
	cleanupRuns(t, dsn, "tsk_pgrs_a")
	defer cleanupRuns(t, dsn, "tsk_pgrs_a")

	s.SetRecord(RunRecord{RunID: "run_pgrs_1", TaskID: "tsk_pgrs_a", WorkspaceID: "ws_pgrs", Status: RunQueued})

	rec, ok := s.Record("run_pgrs_1")
	if !ok {
		t.Fatal("the run was not persisted")
	}
	if rec.TaskID != "tsk_pgrs_a" || rec.WorkspaceID != "ws_pgrs" || rec.Status != RunQueued {
		t.Fatalf("round trip lost data: %+v", rec)
	}
	if rec.UpdatedAt.IsZero() {
		t.Fatal("updated_at was not set")
	}
	if st, ok := s.Get("run_pgrs_1"); !ok || st != RunQueued {
		t.Fatalf("Get = (%q, %v), want (%q, true)", st, ok, RunQueued)
	}
	if _, ok := s.Get("run_pgrs_missing"); ok {
		t.Fatal("an unknown run must not be reported as known")
	}
}

// TestPostgresRunStoreSurvivesAReconnect is the whole point of this store.
func TestPostgresRunStoreSurvivesAReconnect(t *testing.T) {
	s, dsn := newTestPgStore(t)
	cleanupRuns(t, dsn, "tsk_pgrs_b")
	defer cleanupRuns(t, dsn, "tsk_pgrs_b")

	s.SetRecord(RunRecord{RunID: "run_pgrs_survive", TaskID: "tsk_pgrs_b", WorkspaceID: "ws_pgrs", Status: RunRunning})
	s.Close()

	// A brand-new handle with no in-process memory at all, which is what a
	// restarted gateway has.
	fresh, err := NewPostgresRunStore(context.Background(), dsn)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer fresh.Close()

	rec, ok := fresh.Record("run_pgrs_survive")
	if !ok {
		t.Fatal("the run did not survive a new store handle - this is exactly the loss the durable store prevents")
	}
	if rec.Status != RunRunning || rec.TaskID != "tsk_pgrs_b" {
		t.Fatalf("record after reopen = %+v", rec)
	}
	recs, err := fresh.ListByTask("tsk_pgrs_b")
	if err != nil {
		t.Fatalf("ListByTask: %v", err)
	}
	if len(recs) != 1 || recs[0].RunID != "run_pgrs_survive" {
		t.Fatalf("the task tree did not survive: %+v", recs)
	}
}

func TestPostgresRunStoreStatusOnlySetPreservesAttribution(t *testing.T) {
	s, dsn := newTestPgStore(t)
	cleanupRuns(t, dsn, "tsk_pgrs_c")
	defer cleanupRuns(t, dsn, "tsk_pgrs_c")

	s.SetRecord(RunRecord{RunID: "run_pgrs_attr", TaskID: "tsk_pgrs_c", WorkspaceID: "ws_pgrs", Status: RunQueued})
	s.Set("run_pgrs_attr", RunRunning)

	rec, ok := s.Record("run_pgrs_attr")
	if !ok {
		t.Fatal("the run vanished")
	}
	if rec.TaskID != "tsk_pgrs_c" || rec.WorkspaceID != "ws_pgrs" {
		t.Fatalf("a status-only update erased attribution: %+v", rec)
	}
	if rec.Status != RunRunning {
		t.Fatalf("status = %q, want RUNNING", rec.Status)
	}
}

func TestPostgresRunStoreListByTaskIsScopedAndOrdered(t *testing.T) {
	s, dsn := newTestPgStore(t)
	cleanupRuns(t, dsn, "tsk_pgrs_d")
	cleanupRuns(t, dsn, "tsk_pgrs_e")
	defer cleanupRuns(t, dsn, "tsk_pgrs_d")
	defer cleanupRuns(t, dsn, "tsk_pgrs_e")

	s.SetRecord(RunRecord{RunID: "run_pgrs_d1", TaskID: "tsk_pgrs_d", WorkspaceID: "ws_pgrs", Status: RunQueued})
	time.Sleep(5 * time.Millisecond)
	s.SetRecord(RunRecord{RunID: "run_pgrs_d2", TaskID: "tsk_pgrs_d", WorkspaceID: "ws_pgrs", Status: RunRunning})
	s.SetRecord(RunRecord{RunID: "run_pgrs_e1", TaskID: "tsk_pgrs_e", WorkspaceID: "ws_pgrs", Status: RunQueued})

	got, err := s.ListByTask("tsk_pgrs_d")
	if err != nil {
		t.Fatalf("ListByTask: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("ListByTask = %d runs, want 2", len(got))
	}
	if got[0].RunID != "run_pgrs_d1" || got[1].RunID != "run_pgrs_d2" {
		t.Fatalf("ordering is not oldest-first: %s, %s", got[0].RunID, got[1].RunID)
	}
	for _, r := range got {
		if r.TaskID != "tsk_pgrs_d" {
			t.Fatalf("ListByTask leaked a run from another task: %+v", r)
		}
	}
	if empty, err := s.ListByTask(""); err != nil || len(empty) != 0 {
		t.Fatalf("an empty task id must list nothing (got %d, err %v)", len(empty), err)
	}
}

// TestPostgresRunStoreSkipsRedundantWrites guards the write volume. The NATS
// consumer sees one event per line of agent output, so without de-duplication a
// chatty run would issue an UPDATE per line.
func TestPostgresRunStoreSkipsRedundantWrites(t *testing.T) {
	s, dsn := newTestPgStore(t)
	cleanupRuns(t, dsn, "tsk_pgrs_f")
	defer cleanupRuns(t, dsn, "tsk_pgrs_f")

	rec := RunRecord{RunID: "run_pgrs_dedup", TaskID: "tsk_pgrs_f", WorkspaceID: "ws_pgrs", Status: RunRunning}
	s.SetRecord(rec)
	before, ok := s.Record("run_pgrs_dedup")
	if !ok {
		t.Fatal("the run was not written")
	}

	time.Sleep(20 * time.Millisecond)
	for i := 0; i < 20; i++ {
		s.SetRecord(rec)
	}
	after, _ := s.Record("run_pgrs_dedup")
	if !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("updated_at moved on identical writes (%v -> %v): the de-duplication is not working", before.UpdatedAt, after.UpdatedAt)
	}

	// A real change must still land.
	s.SetRecord(RunRecord{RunID: "run_pgrs_dedup", TaskID: "tsk_pgrs_f", WorkspaceID: "ws_pgrs", Status: RunCompleted})
	final, _ := s.Record("run_pgrs_dedup")
	if final.Status != RunCompleted {
		t.Fatalf("a genuine status change was swallowed: %q", final.Status)
	}
	if !final.UpdatedAt.After(before.UpdatedAt) {
		t.Fatal("a genuine change must move updated_at")
	}
}

func TestPostgresRunStoreRetaskingMovesTheRun(t *testing.T) {
	s, dsn := newTestPgStore(t)
	cleanupRuns(t, dsn, "tsk_pgrs_g")
	cleanupRuns(t, dsn, "tsk_pgrs_h")
	defer cleanupRuns(t, dsn, "tsk_pgrs_g")
	defer cleanupRuns(t, dsn, "tsk_pgrs_h")

	s.SetRecord(RunRecord{RunID: "run_pgrs_move", TaskID: "tsk_pgrs_g", WorkspaceID: "ws_pgrs", Status: RunQueued})
	s.SetRecord(RunRecord{RunID: "run_pgrs_move", TaskID: "tsk_pgrs_h", WorkspaceID: "ws_pgrs", Status: RunQueued})

	first, _ := s.ListByTask("tsk_pgrs_g")
	if len(first) != 0 {
		t.Fatalf("the run is still under its old task: %+v", first)
	}
	second, _ := s.ListByTask("tsk_pgrs_h")
	if len(second) != 1 {
		t.Fatalf("the run is not under its new task: %+v", second)
	}
}

// TestPostgresRunStoreRejectsUnknownStatus documents that the table, not the
// code, is the last line of defence: a status nobody declared cannot be stored.
func TestPostgresRunStoreRejectsUnknownStatus(t *testing.T) {
	s, dsn := newTestPgStore(t)
	cleanupRuns(t, dsn, "tsk_pgrs_i")
	defer cleanupRuns(t, dsn, "tsk_pgrs_i")

	s.SetRecord(RunRecord{RunID: "run_pgrs_bad", TaskID: "tsk_pgrs_i", WorkspaceID: "ws_pgrs", Status: "NOT_A_STATUS"})
	if _, ok := s.Record("run_pgrs_bad"); ok {
		t.Fatal("an undeclared status must not reach the table")
	}
}

func TestPostgresCancelledRunStaysCancelled(t *testing.T) {
	s, dsn := newTestPgStore(t)
	cleanupRuns(t, dsn, "tsk_pgrs_cancel")
	defer cleanupRuns(t, dsn, "tsk_pgrs_cancel")

	s.SetRecord(RunRecord{RunID: "run_pgrs_cancel", TaskID: "tsk_pgrs_cancel", WorkspaceID: "ws_pgrs", Status: RunRunning})
	s.Set("run_pgrs_cancel", RunCancelled)
	for _, late := range []string{RunRunning, RunCompleted, RunFailed} {
		s.Set("run_pgrs_cancel", late)
		if st, _ := s.Get("run_pgrs_cancel"); st != RunCancelled {
			t.Fatalf("late %s reopened the run: %s", late, st)
		}
	}
}
