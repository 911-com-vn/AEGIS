package schemagen

import (
	"encoding/json"
	"testing"
)

const sampleHumanJSON = `{
  "principal_id":  "usr_dmin",
  "kind":          "human",
  "tenant_id":     "tnt_acme",
  "dept_id":       "dpt_eng",
  "workspaces":    ["ws_main"],
  "status":        "active",
  "display_name":  "D. Min",
  "email":         "dmin@acme.example"
}`

const sampleAgentJSON = `{
  "principal_id": "agt_refactor_01",
  "kind":         "agent",
  "tenant_id":    "tnt_acme",
  "workspaces":   ["ws_main"],
  "status":       "active"
}`

func TestPrincipalHumanRoundTrip(t *testing.T) {
	var p Principal
	if err := json.Unmarshal([]byte(sampleHumanJSON), &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p.PrincipalID != "usr_dmin" || p.Kind != PrincipalKindHuman {
		t.Errorf("id/kind mismatch: %+v", p)
	}
	if p.Status != PrincipalStatusActive {
		t.Errorf("status: got %s want active", p.Status)
	}
	if len(p.Workspaces) != 1 || p.Workspaces[0] != "ws_main" {
		t.Errorf("workspaces: got %v", p.Workspaces)
	}

	out, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back map[string]any
	if err := json.Unmarshal(out, &back); err != nil {
		t.Fatalf("re-unmarshal: %v", err)
	}
	if back["principal_id"] != "usr_dmin" {
		t.Errorf("round-trip lost principal_id")
	}
}

func TestPrincipalAgentRoundTrip(t *testing.T) {
	var p Principal
	if err := json.Unmarshal([]byte(sampleAgentJSON), &p); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if p.Kind != PrincipalKindAgent {
		t.Errorf("kind: got %s want agent", p.Kind)
	}
	if p.DeptID != "" {
		t.Errorf("dept_id: got %s want empty for agent", p.DeptID)
	}
	if p.DisplayName != "" {
		t.Errorf("display_name: got %s want empty for agent", p.DisplayName)
	}
}
