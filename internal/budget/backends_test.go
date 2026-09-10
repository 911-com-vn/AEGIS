package budget

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// resetTaskBudget removes a task's row so each run starts from zero spend.
// SetLimit deliberately does NOT reset spent_cents (raising a limit must not
// erase spending), so a test that reuses a task id across runs would otherwise
// accumulate spend and fail on the second run — which is exactly what happened
// before this helper existed.
func resetTaskBudget(t *testing.T, dsn, taskID string) {
	t.Helper()
	ctx := context.Background()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("pgx.Connect: %v", err)
	}
	defer func() { _ = db.Close(ctx) }()
	if _, err := db.Exec(ctx, "DELETE FROM task_budget WHERE task_id = $1", taskID); err != nil {
		t.Fatalf("reset %s: %v", taskID, err)
	}
}

// TestPostgresTaskBudgetIntegration only runs when AEGIS_TEST_PG is set
// (dev CI doesn't run a Postgres). Set AEGIS_TEST_PG=postgres://...
// to exercise the production backend.
func TestPostgresTaskBudgetIntegration(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	ctx := context.Background()
	tb, err := NewPostgresTaskBudget(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer tb.Close()
	resetTaskBudget(t, dsn, "sk_test_pg")
	tb.SetLimit("sk_test_pg", 100)
	if err := tb.TryCharge(ctx, "sk_test_pg", 50); err != nil {
		t.Errorf("50: %v", err)
	}
	if err := tb.TryCharge(ctx, "sk_test_pg", 60); err != ErrBudgetExceeded {
		t.Errorf("60: got %v want ErrBudgetExceeded", err)
	}
}

// TestPostgresTaskBudgetConcurrentCharges is the reason the schema has the
// shape it does: the limit is enforced by ONE statement whose WHERE clause the
// server evaluates under the row lock, not by a read-then-write in Go. A
// read-modify-write implementation would let concurrent callers both observe
// headroom and both charge.
func TestPostgresTaskBudgetConcurrentCharges(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	const (
		taskID  = "sk_test_pg_concurrent"
		limit   = 50
		callers = 200
	)
	ctx := context.Background()
	tb, err := NewPostgresTaskBudget(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer tb.Close()
	resetTaskBudget(t, dsn, taskID)
	tb.SetLimit(taskID, limit)

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		accepted int
		rejected int
		other    []error
	)
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			switch err := tb.TryCharge(ctx, taskID, 1); {
			case err == nil:
				mu.Lock()
				accepted++
				mu.Unlock()
			case errors.Is(err, ErrBudgetExceeded):
				mu.Lock()
				rejected++
				mu.Unlock()
			default:
				mu.Lock()
				other = append(other, err)
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()

	if len(other) > 0 {
		t.Fatalf("unexpected errors: %v", other)
	}
	if accepted != limit {
		t.Errorf("accepted %d charges, want exactly %d (the limit) — the check is not atomic", accepted, limit)
	}
	if rejected != callers-limit {
		t.Errorf("rejected %d, want %d", rejected, callers-limit)
	}
	if got := tb.Spent(taskID); got != limit {
		t.Errorf("spent=%d want %d", got, limit)
	}
}

// TestRedisCycleDetectorIntegration only runs when AEGIS_TEST_REDIS is
// set (e.g., localhost:6379).
func TestRedisCycleDetectorIntegration(t *testing.T) {
	addr := os.Getenv("AEGIS_TEST_REDIS")
	if addr == "" {
		t.Skip("set AEGIS_TEST_REDIS to run")
	}
	ctx := context.Background()
	cd, err := NewRedisCycleDetector(ctx, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer cd.Close()
	fp := Fingerprint{NodeID: "n1", Engine: "engine", TaskID: "sk_test_rc_task"}
	for i := 0; i < 2; i++ {
		if err := cd.Register(ctx, fp, "hello"); err != nil {
			t.Fatal(err)
		}
	}
	if err := cd.Register(ctx, fp, "hello"); err != ErrCycleDetected {
		t.Errorf("3rd: got %v want ErrCycleDetected", err)
	}
}

// TestPostgresRuntimeAccounting exercises the migration-0013 path against the
// real schema. Two properties matter, and both are asserted:
//
//  1. spent_cents stays the AUTHORITATIVE total and runtime_charge_cents is a
//     SUBSET of it, not an extra charge. AddRuntime must therefore NOT move
//     spent_cents — moving it would double-charge the task.
//  2. the runtime columns accumulate across runs.
func TestPostgresRuntimeAccounting(t *testing.T) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	ctx := context.Background()
	tb, err := NewPostgresTaskBudget(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer tb.Close()

	const task = "sk_test_pg_runtime"
	resetTaskBudget(t, dsn, task)
	tb.SetLimit(task, 10_000)

	n, err := ChargeRuntime(ctx, tb, task, 30*time.Minute, DefaultRuntimeRate)
	if err != nil {
		t.Fatalf("ChargeRuntime: %v", err)
	}
	if n != 400 {
		t.Fatalf("30 min at $0.08/h = 400 tenths, got %d", n)
	}
	if got := tb.Spent(task); got != 400 {
		t.Fatalf("spent=%d want 400", got)
	}
	ms, tenths := tb.RuntimeTotals(task)
	if wantMs := (30 * time.Minute).Milliseconds(); ms != wantMs || tenths != 400 {
		t.Fatalf("runtime totals = (%d ms, %d tenths), want (%d, 400)", ms, tenths, wantMs)
	}

	// Recording more runtime must not move the money a second time.
	if err := tb.AddRuntime(ctx, task, time.Hour, 800); err != nil {
		t.Fatalf("AddRuntime: %v", err)
	}
	if got := tb.Spent(task); got != 400 {
		t.Fatalf("AddRuntime must not re-charge spent_cents: spent=%d want 400", got)
	}
	ms2, tenths2 := tb.RuntimeTotals(task)
	wantMs2 := (30 * time.Minute).Milliseconds() + (time.Hour).Milliseconds()
	if ms2 != wantMs2 || tenths2 != 1200 {
		t.Fatalf("runtime totals must accumulate: got (%d, %d), want (%d, 1200)", ms2, tenths2, wantMs2)
	}

	// A charge past the limit is refused and leaves BOTH sides untouched,
	// which is the ordering ChargeRuntime guarantees (money first).
	before, _ := tb.RuntimeTotals(task)
	if _, err := ChargeRuntime(ctx, tb, task, 100*time.Hour, DefaultRuntimeRate); !errors.Is(err, ErrBudgetExceeded) {
		t.Fatalf("want ErrBudgetExceeded, got %v", err)
	}
	if got := tb.Spent(task); got != 400 {
		t.Fatalf("a rejected charge moved spent: %d", got)
	}
	if after, _ := tb.RuntimeTotals(task); after != before {
		t.Fatalf("a rejected charge moved the runtime totals: %d -> %d", before, after)
	}
}
