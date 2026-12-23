package cluster

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func labelsNode(id string, load int, labels ...string) NodeStatus {
	return NodeStatus{
		NodeID: id, Online: true, Active: true, ActiveLoad: load,
		LastHeartbeat: time.Now(), Labels: labels,
	}
}

func TestSanitizeLabels(t *testing.T) {
	got := SanitizeLabels([]string{" Linux ", "docker", "docker", "isolation:gVisor", "bad label", "", "gpu:a100"})
	want := []string{"linux", "docker", "isolation:gvisor", "gpu:a100"}
	if len(got) != len(want) {
		t.Fatalf("SanitizeLabels = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("SanitizeLabels[%d] = %q, want %q", i, got[i], want[i])
		}
	}
	if SanitizeLabels(nil) != nil {
		t.Error("SanitizeLabels(nil) must be nil")
	}
	many := make([]string, 0, MaxRunnerLabels+10)
	for i := 0; i < MaxRunnerLabels+10; i++ {
		many = append(many, fmt.Sprintf("l%d", i))
	}
	if n := len(SanitizeLabels(many)); n != MaxRunnerLabels {
		t.Fatalf("SanitizeLabels cap = %d, want %d", n, MaxRunnerLabels)
	}
}

func TestPickNodeForSubsetMatchLeastLoaded(t *testing.T) {
	reg := NewRegistry()
	reg.Upsert(labelsNode("node_a", 0, "linux"))
	reg.Upsert(labelsNode("node_b", 4, "linux", "docker"))
	reg.Upsert(labelsNode("node_c", 1, "linux", "docker", "isolation:gvisor"))
	d := NewDispatcher(reg)

	got, err := d.PickNodeFor(context.Background(), []string{"linux", "docker"})
	if err != nil || got != "node_c" {
		t.Fatalf("PickNodeFor(linux,docker) = %q, %v; want node_c (least loaded matching)", got, err)
	}
	reg.Upsert(labelsNode("node_d", 0, "linux", "isolation:gvisor"))
	got, err = d.PickNodeFor(context.Background(), []string{"linux", "isolation:gvisor"})
	if err != nil || got != "node_d" {
		t.Fatalf("PickNodeFor(linux,isolation:gvisor) = %q, %v; want node_d", got, err)
	}
	// Empty selector behaves like PickNode: deterministic tie-break by node_id.
	got, err = d.PickNodeFor(context.Background(), nil)
	if err != nil || got != "node_a" {
		t.Fatalf("PickNodeFor(nil) = %q, %v; want node_a", got, err)
	}
}

func TestPickNodeForNoMatchDistinctFromNoNodes(t *testing.T) {
	reg := NewRegistry()
	reg.Upsert(labelsNode("node_a", 0, "linux"))
	d := NewDispatcher(reg)
	_, err := d.PickNodeFor(context.Background(), []string{"linux", "docker"})
	if !errors.Is(err, ErrNoMatchingNode) {
		t.Fatalf("no match err = %v, want ErrNoMatchingNode", err)
	}
	// Offline / inactive nodes are never candidates, even with the label.
	reg.Upsert(NodeStatus{NodeID: "node_off", Online: false, Active: true, Labels: []string{"docker"}, LastHeartbeat: time.Now()})
	reg.Upsert(NodeStatus{NodeID: "node_sleep", Online: true, Active: false, Labels: []string{"docker"}, LastHeartbeat: time.Now()})
	_, err = d.PickNodeFor(context.Background(), []string{"docker"})
	if !errors.Is(err, ErrNoMatchingNode) {
		t.Fatalf("offline/inactive err = %v, want ErrNoMatchingNode", err)
	}
	// No active node at all is the existing ErrNoNodesAvailable.
	empty := NewRegistry()
	_, err = NewDispatcher(empty).PickNodeFor(context.Background(), []string{"linux"})
	if !errors.Is(err, ErrNoNodesAvailable) {
		t.Fatalf("empty registry err = %v, want ErrNoNodesAvailable", err)
	}
	_, err = NewDispatcher(empty).PickNodeFor(context.Background(), nil)
	if !errors.Is(err, ErrNoNodesAvailable) {
		t.Fatalf("empty registry nil labels err = %v, want ErrNoNodesAvailable", err)
	}
}

func TestRegistrySetLabels(t *testing.T) {
	reg := NewRegistry()
	reg.Register("node_x", time.Now())
	reg.SetLabels("node_x", []string{"Linux", "isolation:gvisor", "linux", "bad label"})
	st, ok := reg.Get("node_x")
	if !ok {
		t.Fatal("node_x missing after Register")
	}
	if len(st.Labels) != 2 || st.Labels[0] != "linux" || st.Labels[1] != "isolation:gvisor" {
		t.Fatalf("labels = %v, want [linux isolation:gvisor]", st.Labels)
	}
	reg.SetLabels("node_x", nil)
	st, _ = reg.Get("node_x")
	if len(st.Labels) != 0 {
		t.Fatalf("cleared labels = %v, want empty", st.Labels)
	}
	reg.SetLabels("unknown_node", []string{"linux"}) // no-op, must not create
	if _, exists := reg.Get("unknown_node"); exists {
		t.Error("SetLabels must not create an unknown node")
	}
}
