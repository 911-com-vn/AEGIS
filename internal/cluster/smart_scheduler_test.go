package cluster

import (
	"context"
	"testing"
	"time"
)

func TestSmartSchedulerWeightedPreferenceBeatsAlphabeticalTie(t *testing.T) {
	reg := NewRegistry()
	now := time.Now()
	reg.RegisterNode("node_agy_01", now, []string{"os:windows", "engine:claude"}, true)
	reg.SetCapacity("node_agy_01", 1, 50)
	reg.RegisterNode("node_linux_interdata_01", now, []string{"os:linux", "engine:claude"}, true)
	reg.SetCapacity("node_linux_interdata_01", 2, 100)

	d := NewDispatcher(reg)
	got, err := d.PickNodeForEngine(context.Background(), nil, "claude")
	if err != nil {
		t.Fatalf("PickNodeForEngine: %v", err)
	}
	if got != "node_linux_interdata_01" {
		t.Fatalf("got %q, want node_linux_interdata_01 (higher weight beats alphabetical order)", got)
	}
}

func TestSmartSchedulerLoadRatioAndHardConcurrencyCap(t *testing.T) {
	reg := NewRegistry()
	now := time.Now()
	reg.Upsert(NodeStatus{
		NodeID: "node_linux_01", Online: true, Active: true, LastHeartbeat: now,
		ActiveLoad: 1, MaxConcurrency: 2, Weight: 100,
	})
	reg.Upsert(NodeStatus{
		NodeID: "node_win_01", Online: true, Active: true, LastHeartbeat: now,
		ActiveLoad: 1, MaxConcurrency: 1, Weight: 50,
	})
	d := NewDispatcher(reg)
	got, err := d.PickNode(context.Background())
	if err != nil {
		t.Fatalf("PickNode: %v", err)
	}
	if got != "node_linux_01" {
		t.Fatalf("got %q, want node_linux_01 (load 1/2 vs capped 1/1)", got)
	}

	// Fill node_linux_01 to 2/2 -> no eligible capacity left.
	reg.Upsert(NodeStatus{
		NodeID: "node_linux_01", Online: true, Active: true, LastHeartbeat: now,
		ActiveLoad: 2, MaxConcurrency: 2, Weight: 100,
	})
	if _, err := d.PickNode(context.Background()); err != ErrNoNodesAvailable {
		t.Fatalf("expected ErrNoNodesAvailable when all nodes at MaxConcurrency, got %v", err)
	}
}

func TestSmartSchedulerResourceProtectionRAMAndDisk(t *testing.T) {
	reg := NewRegistry()
	now := time.Now()
	reg.RegisterNode("node_a_low_disk", now, nil, true)
	reg.SetCapacity("node_a_low_disk", 2, 200)
	reg.UpdateMetrics("node_a_low_disk", 10, 40, 500*1024*1024) // 500 MiB < 2 GiB

	reg.RegisterNode("node_b_high_ram", now, nil, true)
	reg.SetCapacity("node_b_high_ram", 2, 200)
	reg.UpdateMetrics("node_b_high_ram", 10, 95.0, 20*1024*1024*1024) // 95% >= 92%

	reg.RegisterNode("node_c_healthy", now, nil, true)
	reg.SetCapacity("node_c_healthy", 2, 50)
	reg.UpdateMetrics("node_c_healthy", 20, 55.0, 30*1024*1024*1024)

	d := NewDispatcher(reg)
	got, err := d.PickNode(context.Background())
	if err != nil {
		t.Fatalf("PickNode: %v", err)
	}
	if got != "node_c_healthy" {
		t.Fatalf("got %q, want node_c_healthy (skipping low-disk and high-RAM nodes)", got)
	}
}

func TestSmartSchedulerInfraCircuitBreakerAndHalfOpenFallback(t *testing.T) {
	reg := NewRegistry()
	now := time.Now()
	reg.RegisterNode("node_fast", now, nil, true)
	reg.SetCapacity("node_fast", 2, 100)
	reg.RegisterNode("node_backup", now, nil, true)
	reg.SetCapacity("node_backup", 2, 50)

	// Trip circuit breaker on node_fast after 3 consecutive infra failures.
	for i := 0; i < DefaultInfraCircuitThreshold; i++ {
		reg.RecordInfraFailure("node_fast", now)
	}
	d := NewDispatcher(reg)
	got, err := d.PickNode(context.Background())
	if err != nil {
		t.Fatalf("PickNode: %v", err)
	}
	if got != "node_backup" {
		t.Fatalf("got %q, want node_backup while node_fast is in cooldown", got)
	}

	// If ALL nodes are in cooldown, half-open fallback still picks best node rather than stalling.
	for i := 0; i < DefaultInfraCircuitThreshold; i++ {
		reg.RecordInfraFailure("node_backup", now)
	}
	got, err = d.PickNode(context.Background())
	if err != nil {
		t.Fatalf("expected half-open fallback, got err: %v", err)
	}
	if got != "node_fast" {
		t.Fatalf("got %q, want node_fast as best half-open probe", got)
	}

	// RecordRunSuccess clears cooldown immediately.
	reg.RecordRunSuccess("node_fast")
	if s, ok := reg.Get("node_fast"); !ok || !s.CooldownUntil.IsZero() || s.ConsecutiveInfraFailures != 0 {
		t.Fatalf("expected cooldown cleared after success, got %+v", s)
	}
}
