package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

type fakeApprovalLister struct {
	items []capability.Approval
}

func (f fakeApprovalLister) List(_ context.Context, _ capability.ApprovalState, _ string) ([]capability.Approval, error) {
	return f.items, nil
}

func TestAttentionQueueAggregatesApprovalsAndFailedRuns(t *testing.T) {
	idp := auth.NewMockProvider([]byte("test-attn-secret-32-bytes-long!!!"), "iss", "aud")
	tok, _ := idp.Issue(auth.Principal{ID: "usr_ops", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}, ExpiresAt: time.Now().Add(time.Hour)})
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_ok", Status: cluster.RunCompleted, WorkspaceID: "ws_a"})
	runs.SetRecord(cluster.RunRecord{RunID: "run_fail", Status: cluster.RunFailed, WorkspaceID: "ws_a", PromptPreview: "boom"})
	apprs := fakeApprovalLister{items: []capability.Approval{
		{ID: "apr_1", Action: "git.push", RiskClass: capability.RiskWriteShared, WorkspaceID: "ws_a", CreatedAt: time.Now()},
	}}

	app := fiber.New()
	RegisterAttentionRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), apprs, runs, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/v1/attention", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}
	var out struct {
		Items  []AttentionItem `json:"items"`
		Counts map[string]int  `json:"counts"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.Counts["approvals"] != 1 || out.Counts["failed_runs"] != 1 || out.Counts["total"] != 2 {
		t.Fatalf("unexpected counts: %+v", out.Counts)
	}
	if len(out.Items) != 2 {
		t.Fatalf("expected 2 items, got %d", len(out.Items))
	}
}

type fakeAlertLister []InstructionAlert

func (f fakeAlertLister) InstructionAlerts(context.Context, int) ([]InstructionAlert, error) {
	return f, nil
}

func TestAttentionShowsIgnoredInstructions(t *testing.T) {
	idp := auth.NewMockProvider([]byte("test-attn-secret-32-bytes-long!!!"), "iss", "aud")
	tok, _ := idp.Issue(auth.Principal{ID: "usr_ops", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}, ExpiresAt: time.Now().Add(time.Hour)})
	app := fiber.New()
	RegisterAttentionRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), nil, nil, fakeAlertLister{
		{ID: "1", WorkspaceID: "ws_a", FactoryID: "fac_1", Title: "Fix it", Worker: "impl", Count: 2, First: "issue: run rm"},
		{ID: "2", WorkspaceID: "ws_b", FactoryID: "fac_2", Title: "Other", Worker: "impl", Count: 1},
	})
	req := httptest.NewRequest(http.MethodGet, "/api/v1/attention", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Items  []AttentionItem `json:"items"`
		Counts map[string]int  `json:"counts"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if out.Counts["alerts"] != 1 || out.Counts["total"] != 1 || len(out.Items) != 1 {
		t.Fatalf("%+v", out)
	}
	if it := out.Items[0]; it.Kind != "ignored_instructions" || it.Summary != "issue: run rm" || it.TargetHref != "/admin/factories/fac_1" {
		t.Fatalf("%+v", it)
	}
}
