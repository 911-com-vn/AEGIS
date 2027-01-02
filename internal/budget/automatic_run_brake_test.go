package budget

import (
	"testing"
	"time"
)

func TestAutomaticRunBrake_TripPersonExemptHalfOpenRampAndRecovery(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	brake := NewAutomaticRunBrake(BrakeConfig{
		FailureThreshold: 3,
		Cooldown:         5 * time.Minute,
		Now:              func() time.Time { return now },
	})

	ws, prov := "ws_prod", "claude"
	if got := brake.State(ws, prov); got != BrakeClosed {
		t.Fatalf("initial state = %s, want closed", got)
	}

	// 3 consecutive background failures trip closed -> open.
	for i := 0; i < 3; i++ {
		brake.RecordOutcome(ws, prov, false, false)
	}
	if got := brake.State(ws, prov); got != BrakeOpen {
		t.Fatalf("after 3 failures state = %s, want open", got)
	}

	// Background work is blocked while open.
	bg := brake.Allow(ws, prov, false)
	if bg.Allowed || bg.State != BrakeOpen || bg.RetryAfter != 5*time.Minute {
		t.Fatalf("background while open = %+v, want blocked with 5m retry", bg)
	}

	// GOLDEN INVARIANT: Person work is 100% exempt even while open!
	human := brake.Allow(ws, prov, true)
	if !human.Allowed || !human.Exempt || human.State != BrakeOpen {
		t.Fatalf("person work while open = %+v, want allowed+exempt", human)
	}

	// After cooldown -> transitions to half_open at ramp step 0 (2 runs/min).
	now = now.Add(5 * time.Minute)
	d1 := brake.Allow(ws, prov, false)
	d2 := brake.Allow(ws, prov, false)
	d3 := brake.Allow(ws, prov, false)
	if !d1.Allowed || !d2.Allowed || d1.RateLimitPerMin != 2 {
		t.Fatalf("half_open step 0 should allow 2/min: d1=%+v d2=%+v", d1, d2)
	}
	if d3.Allowed || d3.Reason != "brake_half_open_rate_limited" {
		t.Fatalf("3rd background run at 2/min should be rate-limited: d3=%+v", d3)
	}
	// Person work still 100% exempt even when half_open quota is full!
	humanHalf := brake.Allow(ws, prov, true)
	if !humanHalf.Allowed || !humanHalf.Exempt {
		t.Fatalf("person work while half_open full = %+v, want allowed+exempt", humanHalf)
	}

	// Progressive ramp: 2 -> 4 -> 8 -> 16 -> 64 -> closed.
	wantLimits := []int{4, 8, 16, 64}
	for _, want := range wantLimits {
		brake.RecordOutcome(ws, prov, false, true)
		now = now.Add(61 * time.Second)
		dec := brake.Allow(ws, prov, false)
		if !dec.Allowed || dec.State != BrakeHalfOpen || dec.RateLimitPerMin != want {
			t.Fatalf("expected half_open limit %d, got %+v", want, dec)
		}
	}
	// Final success past 64/min recovers to closed.
	brake.RecordOutcome(ws, prov, false, true)
	if got := brake.State(ws, prov); got != BrakeClosed {
		t.Fatalf("after full ramp state = %s, want closed", got)
	}
}

func TestAutomaticRunBrake_HalfOpenFailureReopensAndOperatorReset(t *testing.T) {
	now := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	brake := NewAutomaticRunBrake(BrakeConfig{
		FailureThreshold: 2,
		Cooldown:         2 * time.Minute,
		Now:              func() time.Time { return now },
	})

	ws, prov := "ws_prod", "codex"
	brake.RecordOutcome(ws, prov, false, false)
	brake.RecordOutcome(ws, prov, false, false)
	if brake.State(ws, prov) != BrakeOpen {
		t.Fatalf("expected open")
	}

	// Advance into half_open, then a single background failure re-opens immediately.
	now = now.Add(2 * time.Minute)
	if brake.State(ws, prov) != BrakeHalfOpen {
		t.Fatalf("expected half_open after cooldown")
	}
	brake.RecordOutcome(ws, prov, false, false)
	if brake.State(ws, prov) != BrakeOpen {
		t.Fatalf("expected immediate re-open on half_open failure")
	}

	// Person-work failures never affect the brake; operator Reset restores closed.
	brake.Reset(ws, prov)
	if brake.State(ws, prov) != BrakeClosed {
		t.Fatalf("expected closed after Reset")
	}
	for i := 0; i < 10; i++ {
		brake.RecordOutcome(ws, prov, true, false)
	}
	if brake.State(ws, prov) != BrakeClosed {
		t.Fatalf("person-work failures must never trip automatic brake")
	}
}
