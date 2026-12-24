package workitem

import (
	"testing"
	"time"
)

func TestOrchestrationTrackerSummary(t *testing.T) {
	tr := NewOrchestrationTracker()
	now := time.Now()
	tr.Record("coord_1", "w1", "running", now)
	tr.Record("coord_1", "w2", "completed", now)
	s := tr.Summary("coord_1")
	if s.Total != 2 || s.Running != 1 || s.AllDone {
		t.Fatalf("unexpected summary: %+v", s)
	}
	tr.Record("coord_1", "w1", "completed", now.Add(time.Second))
	if !tr.Summary("coord_1").AllDone {
		t.Fatal("expected AllDone=true")
	}
}
