package schemagen

import (
	"encoding/json"
	"testing"
)

const sampleAuditJSON = `{
  "ledger_seq":      1042,
  "occurred_at":     "2026-09-06T14:22:19.482Z",
  "tenant_id":       "tnt_acme",
  "dept_id":         "dpt_eng",
  "workspace_id":    "ws_main",
  "task_id":         "tsk_01J7Z8Q1AAAAAAAAAAAAAAAAAA",
  "run_id":          "run_01J7Z8Q1AAAAAAAAAAAAAAAAAA",
  "principal_id":    "agt_refactor_01",
  "authority_chain": ["usr_dmin", "agt_refactor_01"],
  "action":          "git.push",
  "feature_flag":    "agent.git.pr_create_draft",
  "command":         "git push origin agent/run_01J7Z8",
  "outcome":         "ok",
  "approval_id":     "apr_01J7Z8Q1AAAAAAAAAAAAAAAAAA",
  "prev_hash":       "a1b2c3d4"
}`

func TestAuditEventRoundTrip(t *testing.T) {
	var ev AuditEvent
	if err := json.Unmarshal([]byte(sampleAuditJSON), &ev); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if ev.LedgerSeq != 1042 {
		t.Errorf("ledger_seq: got %d", ev.LedgerSeq)
	}
	if ev.PrincipalID != "agt_refactor_01" {
		t.Errorf("principal_id: got %s", ev.PrincipalID)
	}
	if len(ev.AuthorityChain) != 2 || ev.AuthorityChain[0] != "usr_dmin" {
		t.Errorf("authority_chain: %v (N5 requires chain reaches a human)", ev.AuthorityChain)
	}
	if ev.Outcome != AuditOutcomeOK {
		t.Errorf("outcome: got %s", ev.Outcome)
	}
	if ev.FeatureFlag != "agent.git.pr_create_draft" {
		t.Errorf("feature_flag: got %s", ev.FeatureFlag)
	}

	out, err := json.Marshal(ev)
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
	chain, ok := back["authority_chain"].([]any)
	if !ok || len(chain) != 2 {
		t.Errorf("round-trip authority_chain: %v", back["authority_chain"])
	}
}
