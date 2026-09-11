package gateway

import (
	"context"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
)

func TestDispatcherPicksLeastLoaded(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{
		NodeID:    "node_a",
		Online:    true,
		Active:    true,
		ActiveLoad: 3,
		LastHeartbeat: time.Now(),
	})
	reg.Upsert(cluster.NodeStatus{
		NodeID:    "node_b",
		Online:    true,
		Active:    true,
		ActiveLoad: 0,
		LastHeartbeat: time.Now(),
	})
	reg.Upsert(cluster.NodeStatus{
		NodeID:    "node_c",
		Online:    true,
		Active:    true,
		ActiveLoad: 7,
		LastHeartbeat: time.Now(),
	})

	disp := cluster.NewDispatcher(reg)
	got, err := disp.PickNode(context.Background())
	if err != nil {
		t.Fatalf("PickNode: %v", err)
	}
	if got != "node_b" {
		t.Errorf("least-loaded: got %q want node_b (ActiveLoad 0)", got)
	}
}

func TestDispatcherSkipsOffline(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{NodeID: "node_on", Online: true, Active: true, ActiveLoad: 0, LastHeartbeat: time.Now()})
	reg.Upsert(cluster.NodeStatus{NodeID: "node_off", Online: false, Active: true, ActiveLoad: 0, LastHeartbeat: time.Now().Add(-1 * time.Hour)})

	disp := cluster.NewDispatcher(reg)
	got, err := disp.PickNode(context.Background())
	if err != nil {
		t.Fatalf("PickNode: %v", err)
	}
	if got != "node_on" {
		t.Errorf("offline skipped: got %q want node_on", got)
	}
}

func TestDispatcherSkipsInactive(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{NodeID: "node_sleep", Online: true, Active: false, ActiveLoad: 0, LastHeartbeat: time.Now()})
	reg.Upsert(cluster.NodeStatus{NodeID: "node_work", Online: true, Active: true, ActiveLoad: 5, LastHeartbeat: time.Now()})
	disp := cluster.NewDispatcher(reg)
	got, err := disp.PickNode(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got != "node_work" {
		t.Fatalf("got %q", got)
	}
}

func TestDispatcherNoNodes(t *testing.T) {
	reg := cluster.NewRegistry()
	disp := cluster.NewDispatcher(reg)
	_, err := disp.PickNode(context.Background())
	if err == nil {
		t.Error("PickNode with no nodes: expected error")
	}
}

func TestRegistryHeartbeatTimeout(t *testing.T) {
	reg := cluster.NewRegistry()
	reg.Upsert(cluster.NodeStatus{
		NodeID: "node_stale",
		Online: true,
		LastHeartbeat: time.Now().Add(-1 * time.Minute), // 6× heartbeat interval
	})

	// After sweep, node should be marked offline.
	reg.SweepOffline(30 * time.Second)

	got, ok := reg.Get("node_stale")
	if !ok {
		t.Fatal("Get: not found")
	}
	if got.Online {
		t.Error("stale node: expected Online=false after sweep")
	}
}
