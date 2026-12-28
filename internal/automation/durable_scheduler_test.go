package automation

import (
	"testing"
	"time"
)

func TestDurableDeadlineScheduler_ExactNextAndAtomicClaim(t *testing.T) {
	s := NewDurableDeadlineScheduler()
	base := time.Date(2026, 12, 28, 10, 0, 0, 0, time.UTC)
	s.Upsert(DurableDeadline{ID: "dl_2", Kind: "routine", TargetID: "r2", FireAt: base.Add(10 * time.Minute)})
	s.Upsert(DurableDeadline{ID: "dl_1", Kind: "monitor", TargetID: "m1", FireAt: base.Add(2 * time.Minute)})

	next, ok := s.NextDeadline()
	if !ok || next.ID != "dl_1" {
		t.Fatalf("expected dl_1 as earliest deadline, got %+v (ok=%v)", next, ok)
	}

	claimed := s.ClaimDue(base.Add(5*time.Minute), "worker_a", 10)
	if len(claimed) != 1 || claimed[0].ID != "dl_1" {
		t.Fatalf("expected only dl_1 claimed, got %+v", claimed)
	}
	// Second claim at same time returns empty (no double-fire across replicas).
	if dup := s.ClaimDue(base.Add(5*time.Minute), "worker_b", 10); len(dup) != 0 {
		t.Fatalf("expected 0 duplicate claims, got %+v", dup)
	}
}
