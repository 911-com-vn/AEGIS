package capability

import (
	"errors"
	"testing"
	"time"
)

var testExpiry = time.Now().Add(24 * time.Hour)

func mkParent() *Claims {
	return &Claims{
		Subject: "usr_alice", Workspace: "ws_test",
		Scope:   Scope{"agent.read", "agent.dispatch"},
		Depth:   1, MaxDepth: 4,
		BudgetID: "task_root",
		IssuedAt: time.Now(), ExpiresAt: testExpiry,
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

func TestAttenuateRejectsWiderWorkspaceRiskAndExpiry(t *testing.T) {
	for name, tc := range map[string]struct {
		widen func(p, d *Claims)
		want  error
	}{
		"workspace":    {func(_, d *Claims) { d.Workspace = "ws_other" }, ErrAttenuateWorkspace},
		"risk":         {func(p, d *Claims) { p.RiskClass, d.RiskClass = RiskRead, RiskWriteLocal }, ErrAttenuateRisk},
		"unknown risk": {func(p, d *Claims) { p.RiskClass, d.RiskClass = RiskDestructive, "root" }, ErrAttenuateRisk},
		"expiry":       {func(_, d *Claims) { d.ExpiresAt = d.ExpiresAt.Add(time.Second) }, ErrAttenuateExpiry},
	} {
		p, d := mkParent(), mkDerived()
		tc.widen(p, d)
		if err := Attenuate(p, d); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v want %v", name, err, tc.want)
		}
	}
}
