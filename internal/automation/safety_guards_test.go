package automation

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/queue"
)

type stubEnqueuer struct {
	fn    func(ctx context.Context, t queue.DispatchTask) (string, error)
	tasks []queue.DispatchTask
}

func (s *stubEnqueuer) Enqueue(ctx context.Context, t queue.DispatchTask) (string, error) {
	if s.fn != nil {
		id, err := s.fn(ctx, t)
		if err != nil {
			return "", err
		}
		s.tasks = append(s.tasks, t)
		return id, nil
	}
	s.tasks = append(s.tasks, t)
	return t.RunID, nil
}

func TestAutoPauseObserver_QuotaAndRegularThresholds(t *testing.T) {
	store := NewInMemoryAutomationStore()
	ctx := context.Background()
	_ = store.Create(ctx, Automation{
		ID:          "aut_quota",
		WorkspaceID: "ws_1",
		Enabled:     true,
		Trigger:     Trigger{Kind: TriggerInterval, IntervalSeconds: 60},
		Template:    TaskTemplate{WorkspaceID: "ws_1", Prompt: "scan", Engine: "claude"},
	})
	_ = store.Create(ctx, Automation{
		ID:          "aut_regular",
		WorkspaceID: "ws_1",
		Enabled:     true,
		Trigger:     Trigger{Kind: TriggerInterval, IntervalSeconds: 60},
		Template:    TaskTemplate{WorkspaceID: "ws_1", Prompt: "scan", Engine: "claude"},
	})

	obs := NewAutoPauseObserver(nil, store, nil, AutoPauseConfig{
		MaxConsecutiveFailures:      5,
		MaxConsecutiveQuotaFailures: 3,
	})

	// 2 quota failures -> still enabled
	for i := 0; i < 2; i++ {
		obs.Observe(budget.RunEvent{TaskID: "auto:aut_quota", Type: "failed", Engine: "claude", DiagnosticCategory: "quota"})
	}
	a, _ := store.Get(ctx, "aut_quota")
	if !a.Enabled || a.ConsecutiveFailures != 2 {
		t.Fatalf("after 2 quota failures: enabled=%v failures=%d", a.Enabled, a.ConsecutiveFailures)
	}
	// 3rd quota failure -> auto-paused!
	obs.Observe(budget.RunEvent{TaskID: "auto:aut_quota", Type: "failed", Engine: "claude", DiagnosticCategory: "quota"})
	a, _ = store.Get(ctx, "aut_quota")
	if a.Enabled || a.AutoPausedReason == "" {
		t.Fatalf("expected aut_quota to be auto-paused, got enabled=%v reason=%q", a.Enabled, a.AutoPausedReason)
	}

	// Re-enabling clears auto-pause state and resets consecutive failures
	if err := store.SetEnabled(ctx, "aut_quota", true); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	a, _ = store.Get(ctx, "aut_quota")
	if !a.Enabled || a.ConsecutiveFailures != 0 || a.AutoPausedReason != "" {
		t.Fatalf("expected clean state after re-enable, got %+v", a)
	}

	// Regular failures: 4 failures + 1 success resets counter
	for i := 0; i < 4; i++ {
		obs.Observe(budget.RunEvent{TaskID: "auto:aut_regular", Type: "failed"})
	}
	obs.Observe(budget.RunEvent{TaskID: "auto:aut_regular", Type: "completed"})
	b, _ := store.Get(ctx, "aut_regular")
	if !b.Enabled || b.ConsecutiveFailures != 0 {
		t.Fatalf("expected reset after completion, got enabled=%v failures=%d", b.Enabled, b.ConsecutiveFailures)
	}
	// 5 consecutive regular failures -> auto-paused
	for i := 0; i < 5; i++ {
		obs.Observe(budget.RunEvent{TaskID: "auto:aut_regular", Type: "failed"})
	}
	b, _ = store.Get(ctx, "aut_regular")
	if b.Enabled || b.AutoPausedReason == "" {
		t.Fatalf("expected aut_regular auto-paused after 5 failures, got enabled=%v reason=%q", b.Enabled, b.AutoPausedReason)
	}
}

func TestTickWithOptions_OverlapCapAndCrossTenantIsolation(t *testing.T) {
	store := NewInMemoryAutomationStore()
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()

	// 1. Overlapping run (LastRunID still active) -> must be skipped
	_ = store.Create(ctx, Automation{
		ID:          "aut_overlap",
		WorkspaceID: "ws_1",
		Enabled:     true,
		LastRunID:   "run_still_running",
		Trigger:     Trigger{Kind: TriggerInterval, IntervalSeconds: 60},
		Template:    TaskTemplate{WorkspaceID: "ws_1", Prompt: "p1", Engine: "claude"},
	})
	// 2. Throttled workspace (ErrBurnRateExceeded) -> must NOT abort sibling workspace!
	_ = store.Create(ctx, Automation{
		ID:          "aut_throttled",
		WorkspaceID: "ws_throttled",
		Enabled:     true,
		Trigger:     Trigger{Kind: TriggerInterval, IntervalSeconds: 60},
		Template:    TaskTemplate{WorkspaceID: "ws_throttled", Prompt: "p2", Engine: "claude"},
	})
	// 3. Healthy workspace -> must still fire!
	_ = store.Create(ctx, Automation{
		ID:          "aut_healthy",
		WorkspaceID: "ws_healthy",
		Enabled:     true,
		Trigger:     Trigger{Kind: TriggerInterval, IntervalSeconds: 60},
		Template:    TaskTemplate{WorkspaceID: "ws_healthy", Prompt: "p3", Engine: "claude"},
	})

	enq := &stubEnqueuer{
		fn: func(_ context.Context, task queue.DispatchTask) (string, error) {
			if task.WorkspaceID == "ws_throttled" {
				return "", queue.ErrBurnRateExceeded
			}
			return task.RunID, nil
		},
	}
	seq := 0
	rid := func() string { seq++; return "id" + string(rune('0'+seq)) }
	limiter := NewSlidingWindowLimiter(nil, "test:")

	activeCheck := WithRunActiveChecker(func(_ context.Context, runID string) bool {
		return runID == "run_still_running"
	})
	fired, err := TickWithOptions(ctx, store, enq, nil, rid, now,
		activeCheck,
		WithHourlyFireLimiter(limiter, 2),
	)
	if err != nil {
		t.Fatalf("TickWithOptions unexpected error: %v", err)
	}
	if fired != 1 || len(enq.tasks) != 1 || enq.tasks[0].WorkspaceID != "ws_healthy" {
		t.Fatalf("expected only ws_healthy to fire (fired=%d, tasks=%+v)", fired, enq.tasks)
	}

	// Verify hourly fire cap stops 3rd fire of aut_healthy within same hour
	fired2, err := TickWithOptions(ctx, store, enq, nil, rid, now.Add(2*time.Minute), activeCheck, WithHourlyFireLimiter(limiter, 2))
	if err != nil || fired2 != 1 {
		t.Fatalf("2nd fire expected 1, got %d (err=%v)", fired2, err)
	}
	fired3, err := TickWithOptions(ctx, store, enq, nil, rid, now.Add(4*time.Minute), activeCheck, WithHourlyFireLimiter(limiter, 2))
	if err != nil || fired3 != 0 {
		t.Fatalf("3rd fire should be capped at 2/hr, got %d (err=%v)", fired3, err)
	}
}

func TestTickWithOptions_EngineQuotaHoldAndError(t *testing.T) {
	store := NewInMemoryAutomationStore()
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()
	_ = store.Create(ctx, Automation{
		ID:          "aut_claude",
		WorkspaceID: "ws_1",
		Enabled:     true,
		Trigger:     Trigger{Kind: TriggerInterval, IntervalSeconds: 60},
		Template:    TaskTemplate{WorkspaceID: "ws_1", Prompt: "p", Engine: "claude"},
	})
	enq := &stubEnqueuer{
		fn: func(_ context.Context, _ queue.DispatchTask) (string, error) {
			return "", errors.Join(queue.ErrEngineQuotaCooldown)
		},
	}
	fired, err := TickWithOptions(ctx, store, enq, nil, func() string { return "1" }, now,
		WithEngineQuotaHold(func(_ context.Context, engine string) string {
			if engine == "claude" {
				return "claude in 429 cooldown"
			}
			return ""
		}),
	)
	if err != nil || fired != 0 {
		t.Fatalf("expected 0 fired during quota hold, got fired=%d err=%v", fired, err)
	}
}
