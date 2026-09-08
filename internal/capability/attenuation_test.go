package capability

import (
	"errors"
	"testing"
	"time"
)

func mkParent() *Claims {
	return &Claims{
		Subject: "usr_alice", Workspace: "ws_test",
		Scope:   Scope{"agent.read", "agent.dispatch"},
		Depth:   1, MaxDepth: 4,
		BudgetID: "task_root",
		IssuedAt: time.Now(), ExpiresAt: time.Now().Add(24 * time.Hour),
	}
}
func mkDerived() *Claims {
	c := mkParent()
	c.Depth = 2
	c.Scope = Scope{"agent.read"}
	c.BudgetID = "task_root"
	return c
}

func TestAttenuateHappyPath(t *testing.T) {
	p, d := mkParent(), mkDerived()
	if err := Attenuate(p, d); err != nil {
		t.Fatalf("happy: %v", err)
	}
}

func TestAttenuateRejectsDepthLeap(t *testing.T) {
	p, d := mkParent(), mkDerived()
	d.Depth = 5
	if err := Attenuate(p, d); !errors.Is(err, ErrAttenuateDepth) {
		t.Errorf("got %v want ErrAttenuateDepth", err)
	}
}

func TestAttenuateRejectsExpandedScope(t *testing.T) {
	p, d := mkParent(), mkDerived()
	d.Scope = Scope{"agent.read", "agent.admin.console"} // expanded
	if err := Attenuate(p, d); !errors.Is(err, ErrAttenuateScope) {
		t.Errorf("got %v want ErrAttenuateScope", err)
	}
}

func TestAttenuateRejectsDifferentBudget(t *testing.T) {
	p, d := mkParent(), mkDerived()
	d.BudgetID = "task_other"
	if err := Attenuate(p, d); !errors.Is(err, ErrAttenuateBudget) {
		t.Errorf("got %v want ErrAttenuateBudget", err)
	}
}

func TestAttenuateRejectsMaxDepthExpansion(t *testing.T) {
	p, d := mkParent(), mkDerived()
	d.MaxDepth = p.MaxDepth + 1
	if err := Attenuate(p, d); !errors.Is(err, ErrAttenuateMaxDepth) {
		t.Errorf("got %v want ErrAttenuateMaxDepth", err)
	}
}

func TestAttenuateEmptyScopeIsSubset(t *testing.T) {
	p, d := mkParent(), mkDerived()
	d.Scope = nil
	if err := Attenuate(p, d); err != nil {
		t.Fatalf("empty scope must be subset: %v", err)
	}
}
