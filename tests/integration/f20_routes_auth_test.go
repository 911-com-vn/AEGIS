// tests/integration/f20_routes_auth_test.go — F20 route authz (R29, R1),
// cross-workspace 404, reviewer pool approval guard (403 for agents and
// out-of-pool humans) and read-only MCP tools behind PolicyGate R13.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/aegis/aegis/internal/router"
)

func TestF20RoutesAnonymous401AndCrossWorkspace404(t *testing.T) {
	f := f20NewFixture(t)
	// Seed one proposal and one artifact in workspace A so their IDs exist.
	f20SeedFailures(t, f, "coder", 1, 3*24*time.Hour)
	_, _, err := f.selfEngine.Tick(context.Background(), selfimprove.TickInput{
		WorkspaceID: f20WorkspaceA, FactoryID: f20FactoryA, Trigger: "manual", Principal: f20HumanAdmin(f20WorkspaceA),
	})
	if err != nil {
		t.Fatal(err)
	}
	proposals, _, _ := f.selfStore.ListProposals(context.Background(), f20FactoryA, "", "", "", 10)
	if len(proposals) == 0 {
		t.Fatal("no proposal seeded")
	}
	tokenA := f20Token(t, f, f20HumanAdmin(f20WorkspaceA))
	status, body := f20UploadJSON(t, f, tokenA, f20FactoryA, "", map[string]any{
		"kind": "plan", "work_item_id": "wi_f20_1", "content": "# Plan",
	})
	if status != http.StatusCreated {
		t.Fatalf("seed artifact status=%d body=%s", status, body)
	}
	var seeded struct{ Artifact struct{ ID string `json:"id"` } `json:"artifact"` }
	_ = json.Unmarshal(body, &seeded)
	artID := seeded.Artifact.ID
	proposalID := proposals[0].ID

	targets := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/factories/" + f20FactoryA + "/metrics"},
		{http.MethodGet, "/api/v1/factories/" + f20FactoryA + "/improvements"},
		{http.MethodGet, "/api/v1/improvements/" + proposalID},
		{http.MethodPost, "/api/v1/factories/" + f20FactoryA + "/improvements"},
		{http.MethodGet, "/api/v1/factories/" + f20FactoryA + "/artifacts"},
		{http.MethodPost, "/api/v1/factories/" + f20FactoryA + "/artifacts"},
		{http.MethodGet, "/api/v1/artifacts/" + artID},
		{http.MethodGet, "/api/v1/artifacts/" + artID + "/content"},
		{http.MethodPost, "/api/v1/artifacts/" + artID + "/revoke"},
	}
	tokenB := f20Token(t, f, f20HumanAdmin(f20WorkspaceB))
	for _, tg := range targets {
		// Anonymous -> 401 (R1).
		status, _ := f20Do(t, f.app, tg.method, tg.path, "", nil)
		if status != http.StatusUnauthorized {
			t.Errorf("anon %s %s = %d, want 401", tg.method, tg.path, status)
		}
		// Authenticated but wrong workspace -> 404 (no existence leak).
		status, body := f20Do(t, f.app, tg.method, tg.path, tokenB, map[string]any{"trigger": "manual"})
		if status != http.StatusNotFound {
			t.Errorf("cross-workspace %s %s = %d body=%s, want 404", tg.method, tg.path, status, body)
		}
	}
	// Also check MCP tools are anonymous-401.
	req := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_factory_metrics", bytes.NewReader([]byte(`{}`)))
	resp, err := f.app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("anon MCP tool = %d, want 401", resp.StatusCode)
	}
}

func TestF20ApprovalReviewerPoolAndNoDefinitionApply(t *testing.T) {
	f := f20NewFixture(t)
	f20SeedFailures(t, f, "coder", 1, 3*24*time.Hour)
	_, _, err := f.selfEngine.Tick(context.Background(), selfimprove.TickInput{
		WorkspaceID: f20WorkspaceA, FactoryID: f20FactoryA, Trigger: "manual", Principal: f20HumanAdmin(f20WorkspaceA),
	})
	if err != nil {
		t.Fatal(err)
	}
	proposals, _, _ := f.selfStore.ListProposals(context.Background(), f20FactoryA, "", "", "", 10)
	p := proposals[0]
	var result selfimprove.ResultInput
	result.Target = "definition"
	result.Title = "Candidate improvement"
	result.SummaryMD = "Fix root cause"
	result.HarnessComponentsChanged = []selfimprove.HarnessComponent{selfimprove.ComponentSkill}
	result.DiffPatch = "diff --git a/skills/x/SKILL.md b/skills/x/SKILL.md\n"
	result.Validation.OK = true
	cfg := selfimprove.DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = selfimprove.ModeConsole
	cfg.ReviewerType = selfimprove.ReviewerAdmins
	p, err = f.selfEngine.ProcessResult(context.Background(), selfimprove.ProcessResultInput{
		ProposalID: p.ID, Config: cfg, Result: result, PrincipalID: p.CreatedBy,
	})
	if err != nil || p.Status != selfimprove.StatusProposed || p.ApprovalID == "" {
		t.Fatalf("proposal = %+v err=%v", p, err)
	}
	a, err := f.approvals.Get(context.Background(), p.ApprovalID)
	if err != nil {
		t.Fatal(err)
	}
	if a.Action != "factory.improvement" || a.RiskClass != capability.RiskWriteShared || a.TaskID != "imp:"+p.ID {
		t.Fatalf("approval contract wrong: %+v", a)
	}
	path := "/api/v1/approvals/" + a.ID + "/decision"
	// Agent cannot self-approve write.shared -> 403.
	status, body := f20Do(t, f.app, http.MethodPost, path, f20Token(t, f, f20Agent(f20WorkspaceA)), map[string]any{"decision": "approve"})
	if status != http.StatusForbidden {
		t.Fatalf("agent approval status=%d body=%s", status, body)
	}
	// Human outside reviewer pool (member, not admin) -> 403 reviewer_not_eligible.
	outOfPool := auth.Principal{ID: "usr_f20_outside", Kind: auth.KindHuman, Email: "outside@example.com",
		Workspaces: []string{f20WorkspaceA}, Groups: []string{"member"}}
	status, body = f20Do(t, f.app, http.MethodPost, path, f20Token(t, f, outOfPool), map[string]any{"decision": "approve"})
	if status != http.StatusForbidden || !strings.Contains(string(body), "reviewer_not_eligible") {
		t.Fatalf("out-of-pool approval status=%d body=%s", status, body)
	}
	// Definition bytes remain unchanged before and after approval (R16/R27).
	before, _ := f.factories.GetFactory(context.Background(), f20FactoryA)
	_ = before
	definitionBefore := strings.TrimSpace(before.Name + "|" + before.Alias + "|" + before.Source)
	status, body = f20Do(t, f.app, http.MethodPost, path, f20Token(t, f, f20HumanReviewer(f20WorkspaceA)), map[string]any{
		"decision": "approve", "reason": "reviewed",
	})
	if status != http.StatusOK {
		t.Fatalf("admin approval status=%d body=%s", status, body)
	}
	after, _ := f.factories.GetFactory(context.Background(), f20FactoryA)
	if strings.TrimSpace(after.Name+"|"+after.Alias+"|"+after.Source) != definitionBefore {
		t.Fatal("approval changed factory definition")
	}
	updated, _ := f.selfStore.GetProposal(context.Background(), p.ID)
	if updated.Status != selfimprove.StatusAccepted || updated.DecisionEvidenceID == "" {
		t.Fatalf("accepted proposal = %+v", updated)
	}
	// Audit contains reviewer event.
	found := false
	f.ledger.mu.Lock()
	for _, ev := range f.ledger.events {
		if ev.Action == "self_improvement.reviewed" || ev.Action == "self_improvement.proposed" {
			found = true
		}
	}
	f.ledger.mu.Unlock()
	if !found {
		t.Fatal("missing self_improvement audit events")
	}
}

func TestF20MCPToolsReadOnlyPolicyGate(t *testing.T) {
	f := f20NewFixture(t)
	tools := f.mcpReg.ToolsList()
	var names []string
	for _, tool := range tools {
		names = append(names, tool.Name)
		if strings.HasPrefix(tool.Name, "aegis_improvement") && tool.Name != "aegis_improvement_list" ||
			strings.Contains(tool.Name, "artifact") {
			t.Errorf("unexpected write tool registered: %s", tool.Name)
		}
	}
	joined := strings.Join(names, ",")
	if !strings.Contains(joined, "aegis_factory_metrics") || !strings.Contains(joined, "aegis_improvement_list") {
		t.Fatalf("F20 read-only tools missing: %v", names)
	}
	token := f20Token(t, f, f20HumanAdmin(f20WorkspaceA))
	call := func(name, body string) (int, []byte) {
		req := httptest.NewRequest(http.MethodPost, "/mcp/tools/"+name, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := f.app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		out, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, out
	}
	status, body := call("aegis_factory_metrics", `{"factory_id":"`+f20FactoryA+`"}`)
	if status != http.StatusOK || !strings.Contains(string(body), "spend") {
		t.Fatalf("aegis_factory_metrics status=%d body=%s", status, body)
	}
	status, body = call("aegis_improvement_list", `{"factory_id":"`+f20FactoryA+`"}`)
	if status != http.StatusOK || !strings.Contains(string(body), "items") {
		t.Fatalf("aegis_improvement_list status=%d body=%s", status, body)
	}
	// Cross-workspace via MCP -> 404 factory.not_found.
	status, _ = call("aegis_factory_metrics", `{"factory_id":"`+f20FactoryB+`"}`)
	if status != http.StatusNotFound {
		t.Fatalf("cross-workspace MCP status=%d, want 404", status)
	}
	// Invalid params -> 400 with -32602.
	status, body = call("aegis_factory_metrics", `{}`)
	if status != http.StatusBadRequest || !strings.Contains(string(body), "-32602") {
		t.Fatalf("invalid params status=%d body=%s", status, body)
	}
	// PolicyGate R13: deny rule on a read tool returns 403 policy_deny.
	gate := router.NewPolicyGate(&approval.PolicyConfig{Rules: []approval.PermissionRule{
		{Name: "deny-f20", Tool: "aegis_factory_metrics", Decision: approval.DecisionDeny},
	}}, nil, nil, nil)
	allowed, code, _ := gate.Wrap(t.Context(), auth.Principal{ID: "agt_a"}, "aegis_factory_metrics", []byte(`{}`), "")
	if allowed || code != http.StatusForbidden {
		t.Fatalf("PolicyGate R13 not applied: allowed=%v status=%d", allowed, code)
	}
}
