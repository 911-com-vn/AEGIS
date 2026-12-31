package budget

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/queue"
)

func TestBurnRateGuard_WorkspaceGlobalAndUSDLimits(t *testing.T) {
	g := NewBurnRateGuard(nil, BurnRateConfig{
		WorkspaceMaxRunsPerHour: 3,
		GlobalMaxRunsPerHour:    4,
		WorkspaceMaxUSDPerHour:  10.0,
	})
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()

	// 3 runs in ws_a succeed
	for i := 0; i < 3; i++ {
		if err := g.CheckAndRecordRun(ctx, "ws_a", now.Add(time.Duration(i)*time.Minute)); err != nil {
			t.Fatalf("run %d unexpected err: %v", i, err)
		}
	}
	// 4th run in ws_a blocked by workspace cap
	if err := g.CheckAndRecordRun(ctx, "ws_a", now.Add(5*time.Minute)); !errors.Is(err, queue.ErrBurnRateExceeded) {
		t.Fatalf("expected ErrBurnRateExceeded for ws_a, got %v", err)
	}
	// ws_b can still run 1 (global 4/4)
	if err := g.CheckAndRecordRun(ctx, "ws_b", now.Add(6*time.Minute)); err != nil {
		t.Fatalf("ws_b 1st run unexpected err: %v", err)
	}
	// ws_b 2nd run blocked by global cap (4/4)
	if err := g.CheckAndRecordRun(ctx, "ws_b", now.Add(7*time.Minute)); !errors.Is(err, queue.ErrBurnRateExceeded) {
		t.Fatalf("expected global ErrBurnRateExceeded, got %v", err)
	}
	// HighUtilization detects both global and ws_a at 100%
	alerts := g.HighUtilization(ctx, 0.80, now.Add(8*time.Minute))
	if len(alerts) < 2 {
		t.Fatalf("expected >=2 high utilization alerts, got %+v", alerts)
	}

	// After 61 minutes, rolling window resets; USD cap still guards ws_c
	later := now.Add(61 * time.Minute)
	g.RecordCost("ws_c", 10.5, later)
	if err := g.CheckAndRecordRun(ctx, "ws_c", later.Add(time.Minute)); !errors.Is(err, queue.ErrBurnRateExceeded) {
		t.Fatalf("expected USD burn rate error for ws_c, got %v", err)
	}
}
