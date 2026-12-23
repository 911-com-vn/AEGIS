package connections

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
)

func marshalDTO(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

func testChecker() Checker {
	return Checker{
		TenantForWorkspace: func(_ context.Context, ws string) (string, error) {
			if ws == "ws_a" {
				return "tnt_1", nil
			}
			return "tnt_2", nil
		},
	}
}

func testPrincipal(id string, workspaces []string, admin bool) auth.Principal {
	p := auth.Principal{ID: id, Kind: auth.KindHuman, Workspaces: workspaces}
	if admin {
		p.Flags = []string{"agent.admin.console"}
		p.Groups = []string{"org_admin:tnt_1"}
	}
	return p
}

func TestThreeTierIsolationAndDTONeverLeaksSecret(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	svc := &Service{Store: store, Check: testChecker(), Secret: EnvSecretLookup{}}
	t.Setenv("AEGIS_F21_CONN_SECRET", "ghp_superSecretValue1234567890")

	admin := testPrincipal("usr_admin", []string{"ws_a", "ws_b"}, true)
	editor := testPrincipal("usr_editor", []string{"ws_a"}, false)

	dto, err := svc.CreateOrgConnection(ctx, editor, CreateOrgInput{
		TenantID: "tnt_1", Provider: "github", DisplayName: "GitHub",
		AuthKind: "api_key", SecretRef: "env:AEGIS_F21_CONN_SECRET", CreatedBy: editor.ID,
	})
	if err != ErrForbidden || dto.ID != "" {
		t.Fatalf("non-admin must not create org connection: dto=%+v err=%v", dto, err)
	}

	dto, err = svc.CreateOrgConnection(ctx, admin, CreateOrgInput{
		TenantID: "tnt_1", Provider: "github", DisplayName: "GitHub",
		AuthKind: "api_key", SecretRef: "env:AEGIS_F21_CONN_SECRET", CreatedBy: admin.ID,
	})
	if err != nil || dto.ID == "" {
		t.Fatalf("admin create: dto=%+v err=%v", dto, err)
	}
	if dto.HasSecret != true {
		t.Fatal("DTO should report HasSecret")
	}
	raw, _ := marshalDTO(dto)
	if strings.Contains(raw, "AEGIS_F21_CONN_SECRET") || strings.Contains(raw, "secret_ref") || strings.Contains(raw, "ghp_") {
		t.Fatalf("DTO leaked secret: %s", raw)
	}
	if _, err := svc.CreateOrgConnection(ctx, admin, CreateOrgInput{
		TenantID: "tnt_1", Provider: "github", DisplayName: "Bad",
		AuthKind: "api_key", SecretRef: "ghp_plaintextSecret1234567890", CreatedBy: admin.ID,
	}); err != ErrPlaintextSecret {
		t.Fatalf("plaintext secret must be rejected, got %v", err)
	}

	// Non-admin cannot bind to own or other workspace.
	if _, err := svc.BindWorkspaceConnection(ctx, editor, BindInput{
		WorkspaceID: "ws_a", ConnectionID: dto.ID, Alias: "github_main",
	}); err != ErrForbidden {
		t.Fatalf("non-admin bind own workspace must fail: %v", err)
	}
	if _, err := svc.BindWorkspaceConnection(ctx, editor, BindInput{
		WorkspaceID: "ws_b", ConnectionID: dto.ID, Alias: "github_main",
	}); err != ErrForbidden {
		t.Fatalf("non-admin cross-workspace bind must fail: %v", err)
	}
	// Admin cannot bind tnt_1 credential into ws_b (tnt_2).
	if _, err := svc.BindWorkspaceConnection(ctx, admin, BindInput{
		WorkspaceID: "ws_b", ConnectionID: dto.ID, Alias: "github_main",
	}); err != ErrForbidden {
		t.Fatalf("cross-tenant bind must fail: %v", err)
	}

	wDTO, err := svc.BindWorkspaceConnection(ctx, admin, BindInput{
		WorkspaceID: "ws_a", ConnectionID: dto.ID, Alias: "github_main",
	})
	if err != nil || wDTO.Alias != "github_main" || wDTO.Provider != "github" {
		t.Fatalf("bind: %+v err=%v", wDTO, err)
	}
	raw, _ = marshalDTO(wDTO)
	if strings.Contains(raw, "secret") {
		t.Fatalf("workspace DTO leaked secret: %s", raw)
	}

	// App tier resolves the alias internally; external principal denied.
	resolved, err := svc.Resolve(ctx, editor, "ws_a", "github_main")
	if err != nil || string(resolved.Secret) != "ghp_superSecretValue1234567890" {
		t.Fatalf("resolve: %+v err=%v", resolved, err)
	}
	if _, err := svc.Resolve(ctx, editor, "ws_b", "github_main"); err != ErrNotFound {
		t.Fatalf("cross-workspace resolve must be not_found: %v", err)
	}

	// Revoking connection stops resolution (paused_connection hook seam).
	if err := svc.SetStatus(ctx, admin, dto.ID, StatusRevoked, "token expired"); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Resolve(ctx, editor, "ws_a", "github_main"); err != ErrConnectionUnavailable {
		t.Fatalf("revoked connection must fail: %v", err)
	}
}

func TestSecretUnconfiguredFailsClosed(t *testing.T) {
	ctx := context.Background()
	svc := &Service{Store: NewMemoryStore(), Check: testChecker(), Secret: EnvSecretLookup{}}
	admin := testPrincipal("usr_admin", []string{"ws_a"}, true)
	dto, err := svc.CreateOrgConnection(ctx, admin, CreateOrgInput{
		TenantID: "tnt_1", Provider: "slack", DisplayName: "Slack",
		AuthKind: "webhook_secret", SecretRef: "env:AEGIS_F21_MISSING_SECRET", CreatedBy: admin.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.BindWorkspaceConnection(ctx, admin, BindInput{
		WorkspaceID: "ws_a", ConnectionID: dto.ID, Alias: "slack_ops",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Resolve(ctx, admin, "ws_a", "slack_ops"); err != ErrSecretUnconfigured {
		t.Fatalf("missing secret must fail closed: %v", err)
	}
}
