package router

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
)

func TestAgentsOfAServiceAccountKeepTheToolsOfTheirOwnRun(t *testing.T) {
	account := auth.Principal{ID: "svc_1", ServiceAccountID: "svc_1", Flags: []string{authz.ScopeFactoryRead}}
	agent, inFactory := account, account
	agent.RunID, inFactory.RunID, inFactory.FactoryID = "run_1", "run_1", "fac_1"
	for _, c := range []struct {
		who  auth.Principal
		tool string
		want bool
	}{
		{agent, "aegis_read_result", true},
		{inFactory, "aegis_search_history", true},
		{inFactory, "aegis_playbook_read", true},
		{account, "aegis_read_result", false}, // no run
		{agent, "aegis_decision_search", true},
		{inFactory, "aegis_decision_search", false}, // workspace-wide
		{agent, "aegis_dispatch", false},            // needs a scope
		{agent, "aegis_new_tool", false},
	} {
		got, err := serviceAccountMayUseTool(context.Background(), c.who, c.tool, []byte(`{}`))
		if err != nil || got != c.want {
			t.Errorf("%s for run %q, factory %q = %v, %v", c.tool, c.who.RunID, c.who.FactoryID, got, err)
		}
		if listed := len(serviceAccountToolsOf(c.who, []MCPTool{{Name: c.tool}})) == 1; listed != c.want {
			t.Errorf("%s is listed: %v", c.tool, listed)
		}
	}
}
