// internal/cluster/orphan_sweep_test.go — P2-F2-T3 regression guard.
//
// Verifies that SweepOrphans identifies runs whose node went offline
// (last_heartbeat older than the threshold) and removes them from
// the run index. The production wiring emits `run.orphaned` per
// orphan; this test exercises the testable seam (the data structure
// + the sweep query) that the emitter consumes.
package cluster

import (
	"testing"
	"time"
)

func TestSweepOrphansNoOrphansWhenAllOnline(t *testing.T) {
	reg := NewRegistry()
	idx := NewRunIndex()
	now := time.Now()
	for i, id := range []string{"r1", "r2", "r3"} {
		reg.Upsert(NodeStatus{NodeID: "n" + string(rune('1'+i/10)) + string(rune('0'+i%10)), Online: true, LastHeartbeat: now})
		idx.Put(RunPlacement{RunID: id, NodeID: "n" + string(rune('1'+i/10)) + string(rune('0'+i%10)), StartedAt: now})
	}
	got := idx.SweepOrphans(reg, 30*time.Second, now)
	if len(got) != 0 {
		t.Errorf("expected 0 orphans, got %d", len(got))
	}
	if len(idx.All()) != 3 {
		t.Errorf("expected 3 active runs after sweep, got %d", len(idx.All()))
	}
}

func TestSweepOrphansIdentifiesOfflineNodeRuns(t *testing.T) {
	reg := NewRegistry()
	idx := NewRunIndex()
	now := time.Now()

	// n1 online, n2 offline (last heartbeat 5 min ago)
	reg.Upsert(NodeStatus{NodeID: "n1", Online: true, LastHeartbeat: now})
	reg.Upsert(NodeStatus{NodeID: "n2", Online: false, LastHeartbeat: now.Add(-5 * time.Minute)})

	idx.Put(RunPlacement{RunID: "r1", NodeID: "n1", StartedAt: now})
	idx.Put(RunPlacement{RunID: "r2", NodeID: "n2", StartedAt: now})
	idx.Put(RunPlacement{RunID: "r3", NodeID: "n2", StartedAt: now})

	got := idx.SweepOrphans(reg, 30*time.Second, now)
	if len(got) != 2 {
		t.Errorf("expected 2 orphans (r2, r3), got %d", len(got))
	}
	// Sweep removes orphans from the index.
	if len(idx.All()) != 1 || idx.All()[0].RunID != "r1" {
		t.Errorf("index should retain only r1; got %+v", idx.All())
	}
}

func TestSweepOrphansDoesNotMarkShortOffline(t *testing.T) {
	reg := NewRegistry()
	idx := NewRunIndex()
	now := time.Now()
	// Node offline but only 5s ago — below the 30s threshold.
	reg.Upsert(NodeStatus{NodeID: "n1", Online: false, LastHeartbeat: now.Add(-5 * time.Second)})
	idx.Put(RunPlacement{RunID: "r1", NodeID: "n1", StartedAt: now})
	got := idx.SweepOrphans(reg, 30*time.Second, now)
	if len(got) != 0 {
		t.Errorf("short-offline should NOT be marked orphan; got %d", len(got))
	}
}

func TestSweepOrphansIdempotent(t *testing.T) {
	reg := NewRegistry()
	idx := NewRunIndex()
	now := time.Now()
	reg.Upsert(NodeStatus{NodeID: "n1", Online: false, LastHeartbeat: now.Add(-time.Hour)})
	idx.Put(RunPlacement{RunID: "r1", NodeID: "n1", StartedAt: now})
	// First sweep: emits + removes.
	first := idx.SweepOrphans(reg, 30*time.Second, now)
	if len(first) != 1 {
		t.Fatalf("first sweep: got %d", len(first))
	}
	// Second sweep: nothing to emit (idempotent).
	second := idx.SweepOrphans(reg, 30*time.Second, now)
	if len(second) != 0 {
		t.Errorf("second sweep: got %d (idempotent failure)", len(second))
	}
}
