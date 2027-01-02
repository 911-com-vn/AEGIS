package cluster

import (
	"testing"
	"time"
)

func TestRegistrySetActiveLoad(t *testing.T) {
	reg := NewRegistry()
	reg.RegisterNode("node_a", time.Now(), []string{"os:linux"}, false)
	reg.SetCapacity("node_a", 8, 100)

	reg.SetActiveLoad("node_a", 5)
	st, ok := reg.Get("node_a")
	if !ok {
		t.Fatal("expected node_a to exist")
	}
	if st.ActiveLoad != 5 {
		t.Fatalf("ActiveLoad = %d, want 5", st.ActiveLoad)
	}

	// Negative values clamp to 0.
	reg.SetActiveLoad("node_a", -3)
	st, _ = reg.Get("node_a")
	if st.ActiveLoad != 0 {
		t.Fatalf("ActiveLoad = %d, want 0 after negative clamp", st.ActiveLoad)
	}

	// Unknown node is a no-op.
	reg.SetActiveLoad("node_missing", 4)
}
