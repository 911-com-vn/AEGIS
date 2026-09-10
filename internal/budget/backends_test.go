package budget

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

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
