package automation

import "testing"

func TestTickGuardAndLaneLocker(t *testing.T) {
	var g TickGuard
	inner := false
	ran := g.Run(func() {
		inner = g.Run(func() {})
	})
	if !ran || inner {
		t.Fatalf("expected outer ran=true inner ran=false, got %v %v", ran, inner)
	}

	l := NewLaneLocker()
	count := 0
	l.InLane("a1", func() { count++ })
	if count != 1 {
		t.Fatalf("expected 1, got %d", count)
	}
}
