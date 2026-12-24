package automation

import (
	"testing"
	"time"
)

func TestScheduleSpreadDeterministicAndExactOnce(t *testing.T) {
	max := 5 * time.Minute
	d1 := ScheduleSpreadDuration("auto_a", "2026-12-24T00:00Z", false, max)
	d2 := ScheduleSpreadDuration("auto_a", "2026-12-24T00:00Z", false, max)
	if d1 != d2 {
		t.Fatalf("spread must be deterministic: %v vs %v", d1, d2)
	}
	if d1 < 0 || d1 >= max {
		t.Fatalf("spread out of bounds: %v", d1)
	}
	if got := ScheduleSpreadDuration("auto_a", "once", true, max); got != 0 {
		t.Fatalf("once wait must have 0 spread, got %v", got)
	}
	t0 := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	if !IsScheduleDue(t0, t0, "auto_a", "once", true, max) {
		t.Fatal("once wait must be due at exact deadline")
	}
}
