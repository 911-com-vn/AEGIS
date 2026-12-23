// tests/integration/f21_connections_test.go — R33 (3-tier integrations) and
// R35 (4 agent mode presets) for F21.
package integration

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/workspace/agentmode"
	"github.com/aegis/aegis/internal/workspace/connections"
)

type f21EnvSecret struct{}

func (f21EnvSecret) Lookup(_ context.Context, ref string) ([]byte, error) {
	return connections.EnvSecretLookup{}.Lookup(context.Background(), ref)
}

type f21Checker struct {
	tenants map[string]string
}

func (c f21Checker) TenantForWorkspace(_ context.Context, ws string) (string, error) {
	return c.tenants[ws], nil
}

func f21Principal(id string, workspaces []string, admin bool) auth.Principal {
	p := auth.Principal{ID: id, Kind: auth.KindHuman, Workspaces: workspaces}
	if admin {
		p.Flags = []string{"agent.admin.console"}
		p.Groups = []string{"org_admin:tnt_f21"}
	}
	return p
}

// TestF21MigrationShape verifies the up-only single-transaction 10-table §4 schema.
func TestF21MigrationShape(t *testing.T) {
	raw, err := os.ReadFile("../../db/migrations/0023_workspace_apps_workflows.sql")
	if err != nil {
		t.Fatal(err)
	}
	sql := string(raw)
	if strings.Count(sql, "BEGIN;") != 1 || strings.Count(sql, "COMMIT;") != 1 {
		t.Fatal("migration must be exactly 1 transaction")
	}
	want := []string{
		"org_connections", "workspace_connections", "ws_tables", "ws_fields", "ws_records",
		"ws_change_outbox", "ws_db_snapshots", "outbound_webhooks",
		"workspace_security_scans", "security_findings",
	}
	if n := strings.Count(sql, "CREATE TABLE IF NOT EXISTS "); n != len(want) {
		t.Fatalf("table count = %d, want %d (§4)", n, len(want))
	}
	for _, name := range want {
		if !strings.Contains(sql, "CREATE TABLE IF NOT EXISTS "+name+" (") {
			t.Fatalf("missing table %s", name)
		}
	}
	// No cross-FK to shipped F15-F22 tables.
	for _, forbidden := range []string{"REFERENCES factories", "REFERENCES work_items", "REFERENCES artifacts", "REFERENCES automations", "REFERENCES approvals"} {
		if strings.Contains(sql, forbidden) {
			t.Fatalf("cross-FK prohibited: %s", forbidden)
		}
	}
}

// R33: 3-tier integration isolation, no plaintext secret in API DTOs,
// non-admin cannot bind a connection into another workspace.
func TestF21R33ThreeTierIntegrations(t *testing.T) {
	ctx := context.Background()
	t.Setenv("AEGIS_F21_GITHUB_SECRET", "ghp_realSecretValue1234567890")
	svc := &connections.Service{
		Store: connections.NewMemoryStore(),
		Check: connections.Checker{TenantForWorkspace: (f21Checker{tenants: map[string]string{
			"ws_f21_a": "tnt_f21", "ws_f21_b": "tnt_other",
		}}).TenantForWorkspace},
		Secret: f21EnvSecret{},
	}
	admin := f21Principal("usr_admin", []string{"ws_f21_a", "ws_f21_b"}, true)
	editor := f21Principal("usr_editor", []string{"ws_f21_a"}, false)

	org, err := svc.CreateOrgConnection(ctx, admin, connections.CreateOrgInput{
		TenantID: "tnt_f21", Provider: "github", DisplayName: "GitHub Org",
		AuthKind: "api_key", SecretRef: "env:AEGIS_F21_GITHUB_SECRET", CreatedBy: admin.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	orgJSON, _ := json.Marshal(org)
	if strings.Contains(string(orgJSON), "AEGIS_F21_GITHUB_SECRET") ||
		strings.Contains(string(orgJSON), "ghp_realSecretValue") ||
		strings.Contains(string(orgJSON), "secret_ref") {
		t.Fatalf("org DTO leaked secret: %s", orgJSON)
	}
	list, err := svc.ListOrgConnections(ctx, editor, "tnt_f21")
	if err != connections.ErrForbidden || len(list) != 0 {
		t.Fatalf("non-admin must not list org connections: %+v err=%v", list, err)
	}
	if _, err := svc.BindWorkspaceConnection(ctx, editor, connections.BindInput{
		WorkspaceID: "ws_f21_a", ConnectionID: org.ID, Alias: "github",
	}); err != connections.ErrForbidden {
		t.Fatalf("non-admin bind must fail: %v", err)
	}
	// Admin cannot bind tnt_f21 credential into ws_f21_b (tnt_other).
	if _, err := svc.BindWorkspaceConnection(ctx, admin, connections.BindInput{
		WorkspaceID: "ws_f21_b", ConnectionID: org.ID, Alias: "github",
	}); err != connections.ErrForbidden {
		t.Fatalf("cross-workspace/tenant bind must fail: %v", err)
	}
	bound, err := svc.BindWorkspaceConnection(ctx, admin, connections.BindInput{
		WorkspaceID: "ws_f21_a", ConnectionID: org.ID, Alias: "github",
	})
	if err != nil {
		t.Fatal(err)
	}
	boundJSON, _ := json.Marshal(bound)
	if strings.Contains(string(boundJSON), "secret") {
		t.Fatalf("workspace DTO leaked secret: %s", boundJSON)
	}
	// App/factory tier resolves alias internally; secret never serialized.
	resolved, err := svc.Resolve(ctx, editor, "ws_f21_a", "github")
	if err != nil || string(resolved.Secret) != "ghp_realSecretValue1234567890" {
		t.Fatalf("resolve: %+v err=%v", resolved, err)
	}
	if _, err := svc.Resolve(ctx, editor, "ws_f21_b", "github"); err != connections.ErrNotFound {
		t.Fatalf("cross-workspace alias must be 404: %v", err)
	}
	if err := svc.SetStatus(ctx, admin, org.ID, connections.StatusRevoked, "rotated"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Resolve(ctx, editor, "ws_f21_a", "github"); err != connections.ErrConnectionUnavailable {
		t.Fatalf("revoked connection must trigger paused_connection: %v", err)
	}
}

// R35: chat/plan readonly (no worktree writes), plan artifact+gate,
// auto still blocks destructive through the Approval Broker (S4/S7).
func TestF21R35AgentModePresets(t *testing.T) {
	ctx := context.Background()
	broker := agentmode.NewMemoryApprovalBroker()
	svc := agentmode.NewService(agentmode.Config{Approvals: broker})
	p := f21Principal("usr_alice", []string{"ws_f21_a"}, false)

	// chat/plan cannot write worktree.
	for _, mode := range []string{agentmode.ModeChat, agentmode.ModePlan} {
		_, err := svc.Evaluate(ctx, agentmode.ActionRequest{
			Mode: mode, Principal: p, WorkspaceID: "ws_f21_a", Risk: capability.RiskWriteLocal,
		})
		if err != agentmode.ErrWorktreeWriteDenied {
			t.Fatalf("mode %s must deny worktree writes: %v", mode, err)
		}
	}
	_, planDec, err := svc.PrepareDispatch(ctx, agentmode.ActionRequest{
		Mode: agentmode.ModePlan, Principal: p, WorkspaceID: "ws_f21_a",
		Risk: capability.RiskRead, HasPlanArtifact: true,
	})
	if err != nil || planDec.Profile != "readonly" || planDec.Gate != agentmode.GatePlan {
		t.Fatalf("plan preset: %+v err=%v", planDec, err)
	}
	autoDec, err := svc.Evaluate(ctx, agentmode.ActionRequest{
		Mode: agentmode.ModeAuto, Principal: p, WorkspaceID: "ws_f21_a",
		Risk: capability.RiskDestructive, Scope: "db.drop_table",
	})
	if err != nil || autoDec.Allowed || !autoDec.RequiresApproval || autoDec.ApprovalID == "" {
		t.Fatalf("auto destructive must be blocked by Approval Broker: %+v err=%v", autoDec, err)
	}
	ap, err := broker.Get(ctx, autoDec.ApprovalID)
	if err != nil || ap.RiskClass != capability.RiskDestructive || ap.State != capability.ApprovalPending {
		t.Fatalf("pending destructive approval missing: %+v err=%v", ap, err)
	}
	buildDec, err := svc.Evaluate(ctx, agentmode.ActionRequest{
		Mode: agentmode.ModeBuild, Principal: p, WorkspaceID: "ws_f21_a",
		Risk: capability.RiskWriteShared, Scope: "git.push",
	})
	if err != nil || buildDec.Allowed || !buildDec.RequiresApproval {
		t.Fatalf("build write.shared must require approval: %+v err=%v", buildDec, err)
	}
}
