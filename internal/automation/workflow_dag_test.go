package automation

import "testing"

func TestHasWorkflowCycle(t *testing.T) {
	if HasWorkflowCycle(map[string][]string{"a": {"b"}, "b": {"c"}}) {
		t.Fatal("expected DAG without cycle")
	}
	if !HasWorkflowCycle(map[string][]string{"a": {"b"}, "b": {"a"}}) {
		t.Fatal("expected cycle detected")
	}
}
