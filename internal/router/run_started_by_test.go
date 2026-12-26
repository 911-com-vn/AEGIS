package router

import (
	"net/http"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
)

// Whoever started a run may approve what it asks for, and the ledger shows it.
func TestDecisionRecordsWhoStartedTheRun(t *testing.T) {
	ledger := &chainLedger{}
	app, issue := delegationFixture(t, ledger)
	runs := cluster.NewRunStateStore()
	runStarters = runs
	t.Cleanup(func() { runStarters = nil })
	runs.SetRecord(cluster.RunRecord{RunID: "run_1", WorkspaceID: "ws_a", Status: cluster.RunRunning, StartedBy: "usr_solo"})
	runs.SetRecord(cluster.RunRecord{RunID: "run_b", WorkspaceID: "ws_b", Status: cluster.RunRunning, StartedBy: "usr_secret"})

	store := decisionStore
	for id, run := range map[string]string{"apr_1": "run_1", "apr_2": "run_1", "apr_b": "run_b", "apr_0": ""} {
		store.items[id] = capability.Approval{ID: id, RunID: run, WorkspaceID: "ws_a", PrincipalID: "node:n1",
			Action: "acp.permission:bash", RiskClass: capability.RiskWriteLocal, State: capability.ApprovalPending}
	}
	solo := issue(auth.Principal{ID: "usr_solo", Kind: auth.KindHuman})
	other := issue(auth.Principal{ID: "usr_other", Kind: auth.KindHuman})

	for _, tc := range []struct{ id, token, by, starter string }{
		{"apr_1", solo, "usr_solo", "usr_solo"},
		{"apr_2", other, "usr_other", "usr_solo"},
		{"apr_b", solo, "usr_solo", ""}, // a run of another workspace
		{"apr_0", solo, "usr_solo", ""},
	} {
		if resp := doJSON(t, app, http.MethodPost, "/api/v1/approvals/"+tc.id+"/decision", tc.token, `{"decision":"approve"}`); resp.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d want 200", tc.id, resp.StatusCode)
		}
		var got audit.Event
		for _, ev := range ledger.events {
			if ev.Action == "approval.approve" && ev.ApprovalID == tc.id {
				got = ev
			}
		}
		if got.PrincipalID != tc.by || got.RunStartedBy != tc.starter {
			t.Errorf("%s: decided by %q, run started by %q; want %q, %q", tc.id, got.PrincipalID, got.RunStartedBy, tc.by, tc.starter)
		}
	}
}
