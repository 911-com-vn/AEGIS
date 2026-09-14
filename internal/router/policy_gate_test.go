package router

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/capability"
)

// fakeApprovalStore records every Create so the ask branch can be asserted
// without a database.
type fakeApprovalStore struct {
	created []capability.Approval
}

func (s *fakeApprovalStore) Create(_ context.Context, a capability.Approval) error {
	s.created = append(s.created, a)
	return nil
}

func (s *fakeApprovalStore) Get(_ context.Context, id string) (capability.Approval, error) {
	return capability.Approval{ID: id}, nil
}

func (s *fakeApprovalStore) List(_ context.Context, _ capability.ApprovalState, _ string) ([]capability.Approval, error) {
	return nil, nil
}

func (s *fakeApprovalStore) Update(_ context.Context, _ capability.Approval) error { return nil }

// rulesFrom builds a PolicyConfig the way LoadPolicyConfig would (decisions
// already normalized), without touching the filesystem.
func rulesFrom(rules ...approval.PermissionRule) *approval.PolicyConfig {
	return &approval.PolicyConfig{Rules: rules}
}

// Case (a) of the gate contract: no policy configured (gatewayd env unset)
// must keep the legacy behaviour — every tool runs ungated. This holds both
// for a nil gate (RegisterMCPToolRoutes baseline) and for a gate built with
// a nil config.
func TestPolicyGateUnconfiguredIsAllowAll(t *testing.T) {
	var nilGate *PolicyGate
	if allowed, _, _ := nilGate.Wrap("aegis_dispatch", json.RawMessage("{}")); !allowed {
		t.Fatalf("nil gate must allow every tool, got denied")
	}

	g := NewPolicyGate(nil, &fakeApprovalStore{}, nil, nil)
	if g == nil {
		t.Fatalf("NewPolicyGate(nil cfg) must return a usable gate, got nil")
	}
	if allowed, _, _ := g.Wrap("aegis_dispatch", json.RawMessage("{}")); !allowed {
		t.Fatalf("nil config must allow every tool (legacy behaviour)")
	}
}

// Case (b): a matching deny rule refuses the invocation outright, without
// offering a prompt.
func TestPolicyGateDenyRule(t *testing.T) {
	cfg := &approval.PolicyConfig{Rules: []approval.PermissionRule{{
		Name:     "deny-destructive-shell",
		Tool:     "*",
		Match:    "rm -rf",
		Decision: approval.DecisionDeny,
	}}}
	g := NewPolicyGate(cfg, &fakeApprovalStore{}, nil, nil)

	allowed, status, body := g.Wrap("aegis_dispatch", json.RawMessage(`{"command":"rm -rf /tmp/x"}`))
	if allowed {
		t.Fatalf("deny rule must refuse the invocation")
	}
	if status != 403 {
		t.Fatalf("deny must map to 403, got %d", status)
	}
	m, ok := body.(map[string]any)
	if !ok || m["error"] != "policy_deny" {
		t.Fatalf("deny body must carry error=policy_deny, got %#v", body)
	}
}

// Case (c): an ask rule routes the invocation to the approval flow — the
// gate creates exactly one approval record with the MCP task id, a one-hour
// TTL and the pending state, and answers 202 with the approval id.
func TestPolicyGateAskCreatesApproval(t *testing.T) {
	store := &fakeApprovalStore{}
	cfg := &approval.PolicyConfig{Rules: []approval.PermissionRule{{
		Name:     "ask-dispatch",
		Tool:     "aegis_dispatch",
		Decision: approval.DecisionAsk,
	}}}
	g := NewPolicyGate(cfg, store, nil, nil)

	args := json.RawMessage(`{"workspace_id":"ws_demo","risk_class":"write.local"}`)
	allowed, status, body := g.Wrap("aegis_dispatch", args)
	if allowed {
		t.Fatalf("ask must not execute the tool inline")
	}
	if status != 202 {
		t.Fatalf("ask must map to 202, got %d", status)
	}
	if len(store.created) != 1 {
		t.Fatalf("ask must create exactly one approval, got %d", len(store.created))
	}
	a := store.created[0]
	if a.TaskID != "mcp:aegis_dispatch" {
		t.Fatalf("TaskID must be mcp:<tool>, got %q", a.TaskID)
	}
	if a.State != capability.ApprovalPending {
		t.Fatalf("created approval must be pending, got %q", a.State)
	}
	if a.RiskClass != capability.RiskWriteLocal {
		t.Fatalf("risk_class from args must be honoured, got %q", a.RiskClass)
	}
	if a.WorkspaceID != "ws_demo" {
		t.Fatalf("workspace_id from args must be honoured, got %q", a.WorkspaceID)
	}
	if ttl := a.ExpiresAt.Sub(a.CreatedAt); ttl != time.Hour {
		t.Fatalf("default approval TTL must be 1h, got %v", ttl)
	}
	m, ok := body.(map[string]any)
	if !ok || m["approval_id"] != a.ID || m["state"] != "pending" {
		t.Fatalf("ask body must carry approval_id and state, got %#v", body)
	}
}

// Case (d): Match is case sensitive ON PURPOSE — a shell treats RM -RF and
// rm -rf as different commands, so "RM -RF" must NOT hit the "rm -rf" deny
// rule. With no matching rule the answer is ask, i.e. 202, not 403.
func TestPolicyGateMatchIsCaseSensitive(t *testing.T) {
	store := &fakeApprovalStore{}
	cfg := &approval.PolicyConfig{Rules: []approval.PermissionRule{{
		Name:     "deny-destructive-shell",
		Tool:     "*",
		Match:    "rm -rf",
		Decision: approval.DecisionDeny,
	}}}
	g := NewPolicyGate(cfg, store, nil, nil)

	allowed, status, body := g.Wrap("aegis_dispatch", json.RawMessage(`{"command":"RM -RF /tmp"}`))
	if allowed {
		t.Fatalf("no matching rule falls through to ask, never to allow")
	}
	if status != 202 {
		t.Fatalf("uppercase RM -RF must NOT match the lowercase deny rule; want 202 (ask), got %d", status)
	}
	if len(store.created) != 1 {
		t.Fatalf("ask branch must still create an approval, got %d", len(store.created))
	}
	_ = body
}
