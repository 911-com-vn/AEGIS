package decision

import (
	"context"
	"testing"
)

func TestDeterministicTaskScope(t *testing.T) {
	if got := DeterministicTaskScope("fix", "Fix typo", "Update README.md"); got != TaskScopeSmall {
		t.Fatalf("small typo got %q", got)
	}
	if got := DeterministicTaskScope("review", "Review telemetry", "Inspect internal/decision/telemetry.go and internal/decision/telemetry_test.go"); got != TaskScopeMedium {
		t.Fatalf("2-file review got %q", got)
	}
	if got := DeterministicTaskScope("security_scan", "Deep adversarial security audit", "Audit internal/cluster/node_registry.go, internal/router/tunnel.go, internal/router/decision_proxy.go, node-daemon/scheduler_guard.mjs"); got != TaskScopeLarge {
		t.Fatalf("4-file security_scan got %q", got)
	}
}

func TestClassifyTaskScopeNilClientFailsOpen(t *testing.T) {
	var cli *Client
	res := cli.ClassifyTaskScope(context.Background(), false, "security_scan", "Audit", "Audit a/b.go c/d.go e/f.go g/h.go")
	if !res.Fallback || res.Scope != TaskScopeLarge {
		t.Fatalf("unexpected fallback result: %+v", res)
	}
	sov := cli.ClassifyTaskScope(context.Background(), true, "security_scan", "Audit", "Audit a/b.go c/d.go e/f.go g/h.go")
	if !sov.Fallback || sov.Scope != TaskScopeLarge {
		t.Fatalf("unexpected sovereign fallback result: %+v", sov)
	}
}
