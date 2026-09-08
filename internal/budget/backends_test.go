package budget

import (
	"context"
	"os"
	"testing"
)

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
	tb.SetLimit("sk_test_pg", 100)
	if err := tb.TryCharge(ctx, "sk_test_pg", 50); err != nil {
		t.Errorf("50: %v", err)
	}
	if err := tb.TryCharge(ctx, "sk_test_pg", 60); err != ErrBudgetExceeded {
		t.Errorf("60: got %v want ErrBudgetExceeded", err)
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
