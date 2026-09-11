package cluster

import (
	"testing"
	"time"
)

func TestApplyStandbyLexAndSleepKeepsZero(t *testing.T) {
	r := NewRegistry()
	now := time.Now()
	for _, id := range []string{"node_c", "node_a", "node_b"} {
		r.Register(id, now)
	}
	ApplyStandby(r, Signal{Event: "wake", CountDelta: 2})
	assertActive(t, r, "node_a", true)
	assertActive(t, r, "node_b", true)
	assertActive(t, r, "node_c", true)
	ApplyStandby(r, Signal{Event: "sleep", CountDelta: 0})
	assertActive(t, r, "node_a", true)
	assertActive(t, r, "node_b", false)
	assertActive(t, r, "node_c", false)
}

func TestApplyStandbyWakePlusOne(t *testing.T) {
	r := NewRegistry()
	now := time.Now()
	r.Register("node_a", now)
	r.Register("node_b", now)
	r.Register("node_c", now)
	ApplyStandby(r, Signal{Event: "wake", CountDelta: 1})
	assertActive(t, r, "node_a", true)
	assertActive(t, r, "node_b", true)
	assertActive(t, r, "node_c", false)
}

func TestApplyStandbySingleNodeNeverSleeps(t *testing.T) {
	r := NewRegistry()
	r.Register("only", time.Now())
	ApplyStandby(r, Signal{Event: "sleep"})
	assertActive(t, r, "only", true)
}

func TestSlowQueueDepth(t *testing.T) {
	n := SlowQueueDepth([]QueueStats{
		{Name: "fast:dpt_eng", Pending: 99},
		{Name: "slow:dpt_eng", Pending: 3, Retry: 1},
		{Name: "slow:dpt_default", Pending: 2},
	})
	if n != 6 {
		t.Fatalf("depth=%d want 6", n)
	}
}

func TestStandbySubject(t *testing.T) {
	if got := StandbySubject("node_a"); got != "aegis.v1.cluster.node.node_a.standby" {
		t.Fatalf("%q", got)
	}
}

func assertActive(t *testing.T, r *Registry, id string, want bool) {
	t.Helper()
	s, ok := r.Get(id)
	if !ok || s.Active != want {
		t.Fatalf("%s Active=%v ok=%v want %v", id, s.Active, ok, want)
	}
}
