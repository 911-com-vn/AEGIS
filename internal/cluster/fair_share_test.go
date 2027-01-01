package cluster

import (
	"context"
	"errors"
	"testing"
)

func TestFairShareGuard_WorkspaceCapAndFastLaneReserve(t *testing.T) {
	g := NewFairShareGuard(nil, FairShareConfig{
		WorkspaceMaxConcurrent: 2,
		FastLaneReserveSlots:   1,
	})
	ctx := context.Background()

	// ws_a acquires 2 slow runs (totalCap=8, free=8)
	if err := g.Acquire(ctx, "ws_a", "run_1", "slow", 8, 8); err != nil {
		t.Fatalf("run_1 unexpected err: %v", err)
	}
	if err := g.Acquire(ctx, "ws_a", "run_2", "slow", 8, 7); err != nil {
		t.Fatalf("run_2 unexpected err: %v", err)
	}
	// 3rd concurrent run for ws_a is blocked
	if err := g.Acquire(ctx, "ws_a", "run_3", "slow", 8, 6); !errors.Is(err, ErrFairShareDeferred) {
		t.Fatalf("expected ErrFairShareDeferred for ws_a 3rd run, got %v", err)
	}
	// Sibling workspace ws_b is NOT blocked
	if err := g.Acquire(ctx, "ws_b", "run_4", "slow", 8, 6); err != nil {
		t.Fatalf("ws_b should not be blocked by ws_a: %v", err)
	}

	// Fast-lane reserve: when only 1 free slot left (totalCap=8, free=1), slow is deferred but fast succeeds
	if err := g.Acquire(ctx, "ws_b", "run_5", "slow", 8, 1); !errors.Is(err, ErrFairShareDeferred) {
		t.Fatalf("expected slow run deferred by fast-lane reserve, got %v", err)
	}
	if err := g.Acquire(ctx, "ws_b", "run_chat", "fast", 8, 1); err != nil {
		t.Fatalf("fast-lane run must be allowed in reserved slot, got %v", err)
	}

	// Releasing run_1 frees ws_a to take another run
	g.ReleaseRun(ctx, "run_1")
	if err := g.Acquire(ctx, "ws_a", "run_6", "slow", 8, 5); err != nil {
		t.Fatalf("ws_a after release should succeed, got %v", err)
	}
}
