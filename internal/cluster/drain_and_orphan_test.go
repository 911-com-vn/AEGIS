package cluster

import (
	"reflect"
	"testing"
	"time"
)

func TestDrainGate(t *testing.T) {
	g := NewDrainGate()
	if g.IsDraining("n1") {
		t.Fatal("expected not draining initially")
	}
	g.SetDraining("n1", "cli_replace")
	if !g.IsDraining("n1") {
		t.Fatal("expected draining")
	}
	if r, ok := g.Reason("n1"); !ok || r != "cli_replace" {
		t.Fatalf("unexpected reason: %q %v", r, ok)
	}
	g.SetDraining("n1", "")
	if g.IsDraining("n1") {
		t.Fatal("expected cleared")
	}
}

func TestSweepOrphanedRuns(t *testing.T) {
	s := NewRunStateStore()
	now := time.Now()
	s.runs["r_old_run"] = RunRecord{RunID: "r_old_run", Status: RunRunning, UpdatedAt: now.Add(-10 * time.Minute)}
	s.runs["r_active"] = RunRecord{RunID: "r_active", Status: RunRunning, UpdatedAt: now.Add(-10 * time.Minute)}
	s.runs["r_fresh"] = RunRecord{RunID: "r_fresh", Status: RunQueued, UpdatedAt: now.Add(-10 * time.Second)}
	s.runs["r_done"] = RunRecord{RunID: "r_done", Status: RunCompleted, UpdatedAt: now.Add(-10 * time.Minute)}

	orphaned, err := SweepOrphanedRuns(s, map[string]bool{"r_active": true}, time.Minute, now)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if !reflect.DeepEqual(orphaned, []string{"r_old_run"}) {
		t.Fatalf("orphaned = %v", orphaned)
	}
	if st, _ := s.Get("r_old_run"); st != RunOrphaned {
		t.Fatalf("r_old_run status=%q want %q", st, RunOrphaned)
	}
	if st, _ := s.Get("r_active"); st != RunRunning {
		t.Fatalf("r_active should remain RUNNING, got %q", st)
	}
	if st, _ := s.Get("r_done"); st != RunCompleted {
		t.Fatalf("r_done should remain COMPLETED, got %q", st)
	}
}

func TestApplyStandbyByLabelKeepsEachEngineOnline(t *testing.T) {
	reg := NewRegistry()
	now := time.Now()
	reg.Register("node_agy_01", now)
	reg.SetLabels("node_agy_01", []string{"engine:agy"})
	reg.Register("node_claude_01", now)
	reg.SetLabels("node_claude_01", []string{"engine:claude"})
	reg.Register("node_claude_02", now)
	reg.SetLabels("node_claude_02", []string{"engine:claude"})

	ApplyStandbyByLabel(reg, Signal{Event: "sleep", CountDelta: 0})
	assertActive(t, reg, "node_agy_01", true)
	assertActive(t, reg, "node_claude_01", true)
	assertActive(t, reg, "node_claude_02", false)
}
