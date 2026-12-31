package cluster

import (
	"context"
	"testing"
	"time"
)

func TestQuotaBreaker_TripCooldownHalfOpenAndRecover(t *testing.T) {
	b := NewQuotaBreaker(nil, QuotaBreakerConfig{
		Threshold: 3,
		Window:    5 * time.Minute,
		Cooldown:  10 * time.Minute,
	})
	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()

	// 2 errors -> still closed
	for i := 0; i < 2; i++ {
		opened, _ := b.RecordQuotaError(ctx, "claude", "", now.Add(time.Duration(i)*time.Second))
		if opened {
			t.Fatalf("breaker should not open on error #%d", i+1)
		}
	}
	if blocked, _, _ := b.Check(ctx, "claude", now.Add(5*time.Second)); blocked {
		t.Fatal("expected claude to remain unblocked below threshold")
	}

	// 3rd error -> opens for 10m
	opened, until := b.RecordQuotaError(ctx, "claude", "", now.Add(10*time.Second))
	if !opened || !until.Equal(now.Add(10*time.Second+10*time.Minute)) {
		t.Fatalf("expected breaker open for 10m, got opened=%v until=%v", opened, until)
	}
	if blocked, _, _ := b.Check(ctx, "claude", now.Add(5*time.Minute)); !blocked {
		t.Fatal("expected claude to be blocked during cooldown")
	}
	// Sibling engine unaffected
	if blocked, _, _ := b.Check(ctx, "codex", now.Add(5*time.Minute)); blocked {
		t.Fatal("codex must not be blocked by claude cooldown")
	}

	// After cooldown expires -> first check allows 1 half-open probe, second check blocks
	after := now.Add(11 * time.Minute)
	if blocked, _, _ := b.Check(ctx, "claude", after); blocked {
		t.Fatal("expected first post-cooldown check to allow half-open probe")
	}
	if blocked, _, _ := b.Check(ctx, "claude", after.Add(time.Second)); !blocked {
		t.Fatal("expected concurrent check while half-open probe in flight to be blocked")
	}

	// Half-open probe fails -> exponential backoff doubles cooldown to 20m
	opened2, until2 := b.RecordQuotaError(ctx, "claude", "", after.Add(2*time.Second))
	if !opened2 || !until2.Equal(after.Add(2*time.Second+20*time.Minute)) {
		t.Fatalf("expected doubled 20m cooldown on half-open failure, got opened=%v until=%v", opened2, until2)
	}

	// Success resets breaker completely
	b.RecordSuccess(ctx, "claude", after.Add(25*time.Minute))
	if blocked, _, _ := b.Check(ctx, "claude", after.Add(25*time.Minute)); blocked {
		t.Fatal("expected breaker closed after RecordSuccess")
	}
	if snap := b.Snapshot(ctx, after.Add(25*time.Minute)); len(snap) != 0 {
		t.Fatalf("expected empty snapshot after reset, got %+v", snap)
	}
}
