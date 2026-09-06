package schemagen

import (
	"encoding/json"
	"testing"
	"time"
)

const sampleTokenJSON = `{
  "principal_id":    "agt_refactor_01",
  "kind":            "agent",
  "authority_chain": ["usr_dmin", "agt_orchestrator_01", "agt_refactor_01"],
  "tenant_id":       "tnt_acme",
  "dept_id":         "dpt_eng",
  "workspaces":      ["ws_main"],
  "capabilities": {
    "dispatch": {
      "profiles":       ["software_engineering"],
      "engines":        ["claude-code", "codex"],
      "nodes":          ["node_sg_01"],
      "max_concurrent": 2
    },
    "interrupt": {"scope": "own_subtree"},
    "approve":   {"max_risk": "none"},
    "delegate":  {"max_depth": 1},
    "lease":     true
  },
  "budget":     {"max_usd_per_task": 5.00, "max_runs_per_task": 20},
  "expires_at": "2026-09-06T18:00:00Z"
}`

func TestCapabilityTokenRoundTrip(t *testing.T) {
	var tok CapabilityToken
	if err := json.Unmarshal([]byte(sampleTokenJSON), &tok); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if tok.PrincipalID != "agt_refactor_01" {
		t.Errorf("principal_id: got %s", tok.PrincipalID)
	}
	if tok.Kind != PrincipalKindAgent {
		t.Errorf("kind: got %s", tok.Kind)
	}
	if len(tok.AuthorityChain) != 3 {
		t.Errorf("authority_chain length: got %d want 3", len(tok.AuthorityChain))
	}
	if tok.AuthorityChain[0] != "usr_dmin" || tok.AuthorityChain[2] != "agt_refactor_01" {
		t.Errorf("authority_chain order: %v", tok.AuthorityChain)
	}
	if len(tok.Capabilities.Dispatch.Profiles) != 1 || tok.Capabilities.Dispatch.Profiles[0] != "software_engineering" {
		t.Errorf("dispatch.profiles: %v", tok.Capabilities.Dispatch.Profiles)
	}
	if tok.Capabilities.Dispatch.MaxConcurrent != 2 {
		t.Errorf("max_concurrent: got %d", tok.Capabilities.Dispatch.MaxConcurrent)
	}
	if tok.Capabilities.Approve.MaxRisk != "none" {
		t.Errorf("approve.max_risk: got %s want none (S7)", tok.Capabilities.Approve.MaxRisk)
	}
	if tok.Capabilities.Delegate.MaxDepth != 1 {
		t.Errorf("delegate.max_depth: got %d", tok.Capabilities.Delegate.MaxDepth)
	}
	if tok.Budget.MaxUSDPerTask != 5.00 {
		t.Errorf("budget.max_usd_per_task: got %f", tok.Budget.MaxUSDPerTask)
	}
	if tok.ExpiresAt.IsZero() {
		t.Error("expires_at not parsed")
	}
	if !tok.ExpiresAt.Equal(time.Date(2026, 9, 6, 18, 0, 0, 0, time.UTC)) {
		t.Errorf("expires_at: got %v", tok.ExpiresAt)
	}

	// Round-trip
	out, err := json.Marshal(tok)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back map[string]any
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if back["principal_id"] != "agt_refactor_01" {
		t.Errorf("round-trip lost principal_id")
	}
}
