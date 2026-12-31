package cluster

import (
	"testing"
	"time"
)

func TestRegistry_UpdateReapedContainers(t *testing.T) {
	reg := NewRegistry()
	reg.RegisterNode("node_linux_01", time.Now(), []string{"os:linux"}, true)

	if delta := reg.UpdateReapedContainers("node_linux_01", 3); delta != 3 {
		t.Fatalf("first update delta = %d, want 3", delta)
	}
	if delta := reg.UpdateReapedContainers("node_linux_01", 3); delta != 0 {
		t.Fatalf("same total delta = %d, want 0", delta)
	}
	if delta := reg.UpdateReapedContainers("node_linux_01", 5); delta != 2 {
		t.Fatalf("increment delta = %d, want 2", delta)
	}
	// Daemon restart resets monotonic counter -> delta 0, stores new baseline
	if delta := reg.UpdateReapedContainers("node_linux_01", 1); delta != 0 {
		t.Fatalf("reset delta = %d, want 0", delta)
	}
	n, ok := reg.Get("node_linux_01")
	if !ok {
		t.Fatal("expected node_linux_01 to exist")
	}
	if n.ReapedContainersTotal != 1 {
		t.Fatalf("ReapedContainersTotal = %d, want 1", n.ReapedContainersTotal)
	}
}
