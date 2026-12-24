package approval

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAutomationPolicyStoreFailClosedAndDeletingGuard(t *testing.T) {
	p := filepath.Join(t.TempDir(), "policy.json")
	_ = os.WriteFile(p, []byte("{corrupt json"), 0o600)
	s := NewAutomationPolicyStore(p)
	if s.AutoApproves("agent_1") {
		t.Fatal("corrupt policy must fail closed to DENY_ALL")
	}

	if err := s.SetAgentAutoApprove("agent_1", true); err != nil {
		t.Fatalf("set: %v", err)
	}
	if !s.AutoApproves("agent_1") {
		t.Fatal("expected auto-approve enabled")
	}
	s.MarkDeleting("agent_1", true)
	if s.AutoApproves("agent_1") {
		t.Fatal("deleting agent must never auto-approve")
	}

	s2 := NewAutomationPolicyStore(p)
	if !s2.AutoApproves("agent_1") {
		t.Fatal("expected persisted override after reload")
	}
}
