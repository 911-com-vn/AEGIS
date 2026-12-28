package router

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/org"
	"github.com/gofiber/fiber/v3"
)

type stubArtifactWorkspaceLookup map[string]string

func (m stubArtifactWorkspaceLookup) ArtifactWorkspace(_ context.Context, artifactID string) (string, bool, error) {
	ws, ok := m[artifactID]
	return ws, ok, nil
}

type recordingAuditLedger struct {
	audit.NoopLedger
	events []audit.Event
}

func (l *recordingAuditLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.events = append(l.events, ev)
	return int64(len(l.events)), nil
}

// LV-SEC-1: Non-admin human workspace members cannot self-promote to owner,
// grant themselves permissions, create/revoke invites, edit org-chart, or
// approve join requests; workspace owners/admins and platform admins can.
func TestOrgMutations_RejectNonAdminWorkspaceMemberSelfEscalation(t *testing.T) {
	idp := auth.NewMockProvider([]byte("org-rbac-pass2-test-secret-32byt"), "iss", "aud")
	app := fiber.New()
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	mStore := org.NewMemoryStore()
	gStore := org.NewMemoryGrantsStore()
	hStore := org.NewMemoryHierarchyStore()

	_, _ = mStore.UpsertMember(context.Background(), org.WorkspaceMembership{
		WorkspaceID: "ws_1", PrincipalKind: "human", PrincipalID: "usr_owner", Role: org.RoleOwner, Status: org.StatusActive,
	})
	_, _ = mStore.UpsertMember(context.Background(), org.WorkspaceMembership{
		WorkspaceID: "ws_1", PrincipalKind: "human", PrincipalID: "usr_viewer", Role: org.RoleViewer, Status: org.StatusActive,
	})
	_, rawInv, _ := hStore.CreateInvite(context.Background(), org.WorkspaceInvite{
		WorkspaceID: "ws_1", AllowedJoinTypes: "agent", DefaultRole: org.RoleOperator, InvitedBy: "usr_owner",
	})
	jr, _, _ := hStore.AcceptInvite(context.Background(), rawInv, org.AcceptInviteInput{
		RequestType: "agent", PrincipalID: "agt_new", AgentName: "NewBot",
	})

	RegisterOrgMembersAndTeamsRoutes(api, mStore, audit.NoopLedger{})
	RegisterOrgGrantsRoutes(api, gStore, mStore, audit.NoopLedger{})
	RegisterOrgHierarchyAndInviteRoutes(api, hStore, mStore, audit.NoopLedger{})

	viewerTok, _ := idp.Issue(auth.Principal{ID: "usr_viewer", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}})
	ownerTok, _ := idp.Issue(auth.Principal{ID: "usr_owner", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}})

	forbiddenCases := []struct {
		method, path, body string
	}{
		{http.MethodPut, "/api/v1/workspaces/ws_1/members/usr_viewer", `{"principal_kind":"human","role":"owner","status":"active"}`},
		{http.MethodPost, "/api/v1/workspaces/ws_1/teams", `{"slug":"sec","name":"Sec"}`},
		{http.MethodPut, "/api/v1/workspaces/ws_1/principals/usr_viewer/grants", `{"principal_kind":"human","permission_key":"factory.write"}`},
		{http.MethodPatch, "/api/v1/workspaces/ws_1/agents/agt_1/interaction-permissions", `{"overrides":{"can_message_users":true}}`},
		{http.MethodPut, "/api/v1/workspaces/ws_1/org-chart/reports-to", `{"subordinate_id":"usr_a","manager_id":"usr_viewer"}`},
		{http.MethodPost, "/api/v1/workspaces/ws_1/invites", `{"allowed_join_types":"human","default_role":"owner"}`},
		{http.MethodPost, "/api/v1/workspaces/ws_1/join-requests/" + jr.ID + "/approve", `{}`},
	}
	for _, tc := range forbiddenCases {
		if code, _ := secDo(t, app, tc.method, tc.path, viewerTok, tc.body); code != http.StatusForbidden {
			t.Fatalf("viewer %s %s = %d, want 403", tc.method, tc.path, code)
		}
	}

	// Workspace owner is allowed to create invites and approve join requests.
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/workspaces/ws_1/invites", ownerTok, `{"allowed_join_types":"human","default_role":"operator"}`); code != http.StatusCreated {
		t.Fatalf("owner create invite = %d, want 201", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/workspaces/ws_1/join-requests/"+jr.ID+"/approve", ownerTok, `{}`); code != http.StatusOK {
		t.Fatalf("owner approve join request = %d, want 200", code)
	}
}

// LV-SEC-2: GitHub broker requires work_item_id and standalone nil-lookup fails closed.
func TestPrivacyIdentityRoutes_RequiresWorkItemIDAndFailsClosedWithoutLookup(t *testing.T) {
	idp := auth.NewMockProvider([]byte("privacy-pass2-test-secret-32byte"), "iss", "aud")
	app := fiber.New()
	store := NewPrivacyIdentityStore()
	RegisterPrivacyIdentityRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), nil, store, audit.NoopLedger{})

	userTok, _ := idp.Issue(auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	adminTok, _ := idp.IssueWithFlags(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}}, []string{authz.AdminFlag})

	// Omitting work_item_id must never mint credentials (was HTTP 200 bypass).
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/internal/github-broker/credential", adminTok, `{"trust_tier":"standard"}`); code != http.StatusBadRequest {
		t.Fatalf("empty work_item_id = %d, want 400", code)
	}
	// Non-admin with nil lookup fails closed with 404 stealth on GET/PUT/credential.
	if code, _ := secDo(t, app, http.MethodGet, "/api/v1/work-items/wi_1/privacy", userTok, ""); code != http.StatusNotFound {
		t.Fatalf("nil lookup GET privacy for non-admin = %d, want 404", code)
	}
	if code, _ := secDo(t, app, http.MethodPut, "/api/v1/work-items/wi_1/privacy", userTok, `{"visibility":"private"}`); code != http.StatusNotFound {
		t.Fatalf("nil lookup PUT privacy for non-admin = %d, want 404", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/internal/github-broker/credential", userTok, `{"work_item_id":"wi_1","trust_tier":"standard"}`); code != http.StatusNotFound {
		t.Fatalf("nil lookup credential for non-admin = %d, want 404", code)
	}
}

// LV-SEC-4: GET/POST /api/v1/branch-claims enforces run/workspace ownership.
func TestBranchClaims_EnforcesRunWorkspaceOwnership(t *testing.T) {
	idp := auth.NewMockProvider([]byte("branch-claims-pass2-secret-32byt"), "iss", "aud")
	app := fiber.New()
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_a", WorkspaceID: "ws_a", TaskID: "t_a"})
	runs.SetRecord(cluster.RunRecord{RunID: "run_b", WorkspaceID: "ws_b", TaskID: "t_b"})

	RegisterSystemWiringRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), SystemWiringDeps{
		Runs:         runs,
		BranchClaims: workitem.NewBranchClaimRegistry(),
	})

	aliceTok, _ := idp.Issue(auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	bobTok, _ := idp.Issue(auth.Principal{ID: "usr_b", Kind: auth.KindHuman, Workspaces: []string{"ws_b"}})

	// Alice cannot claim a branch under Bob's run.
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/branch-claims", aliceTok, `{"repo":"org/r","branch":"feat/1","owner_run_id":"run_b"}`); code != http.StatusNotFound {
		t.Fatalf("cross-tenant POST branch-claim = %d, want 404", code)
	}
	// Alice can claim under her own run.
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/branch-claims", aliceTok, `{"repo":"org/r","branch":"feat/1","owner_run_id":"run_a"}`); code != http.StatusCreated {
		t.Fatalf("same-tenant POST branch-claim = %d, want 201", code)
	}
	// Bob's GET /branch-claims must not see Alice's claim.
	code, body := secDo(t, app, http.MethodGet, "/api/v1/branch-claims", bobTok, "")
	if code != http.StatusOK {
		t.Fatalf("GET branch-claims = %d, want 200", code)
	}
	var out struct {
		Items []PGBranchClaim `json:"items"`
	}
	_ = json.Unmarshal(body, &out)
	if len(out.Items) != 0 {
		t.Fatalf("cross-tenant GET branch-claims leaked %d claim(s)", len(out.Items))
	}
}

// LV-SEC-5: Comments & Chats verify resource-to-workspace ownership before creating.
func TestCommentsAndChats_RejectWorkspaceMismatchOnVictimResource(t *testing.T) {
	idp := auth.NewMockProvider([]byte("comments-owner-pass2-secret-32by"), "iss", "aud")
	app := fiber.New()
	factories := stubFactoryLookup{"fac_victim": {ID: "fac_victim", WorkspaceID: "ws_victim"}}
	artifacts := stubArtifactWorkspaceLookup{"art_victim": "ws_victim"}

	RegisterArtifactCommentsAndChatRoutesWithOwners(
		NewAPIGroup(app, idp, audit.NoopLedger{}),
		NewCommentsAndChatStore(),
		nil,
		factories,
		artifacts,
		audit.NoopLedger{},
	)
	attackerTok, _ := idp.Issue(auth.Principal{ID: "usr_atk", Kind: auth.KindHuman, Workspaces: []string{"ws_attacker"}})

	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/artifacts/art_victim/comments", attackerTok, `{"workspace_id":"ws_attacker","anchor_quote":"x","body":"spoof"}`); code != http.StatusNotFound {
		t.Fatalf("comment on victim artifact with attacker workspace = %d, want 404", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/factories/fac_victim/chats", attackerTok, `{"workspace_id":"ws_attacker","title":"spoof"}`); code != http.StatusNotFound {
		t.Fatalf("chat on victim factory with attacker workspace = %d, want 404", code)
	}
}

// LV-SEC-6 & LV-SEC-8: Runtime recovery fails closed when lookup==nil;
// /admin/api/* writes audit ledger entries (R1/R3); GET /nodes/probes requires admin.
func TestRuntimeRecoveryNilLookup_AdminAPIAudit_AndNodeProbesAdmin(t *testing.T) {
	idp := auth.NewMockProvider([]byte("sec-pass2-misc-test-secret-32byt"), "iss", "aud")
	app := fiber.New()
	ledger := &recordingAuditLedger{}
	api := NewAPIGroup(app, idp, ledger)

	RegisterRoutes(app, api, nil, nil, nil, idp, ledger, nil, nil, nil, nil, cluster.NewRunStateStore())
	RegisterRuntimeRecoveryRoutesWithLookup(api, nil, workitem.NewDependencyGraph(), ledger)
	RegisterChatConnectorAndProbeRoutes(api, NewConnectorAndProbeStore())

	userTok, _ := idp.Issue(auth.Principal{ID: "usr_low", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	adminTok, _ := idp.IssueWithFlags(auth.Principal{ID: "usr_adm", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}}, []string{authz.AdminFlag})

	// Runtime recovery with nil lookup fails closed for non-admin.
	if code, _ := secDo(t, app, http.MethodGet, "/api/v1/work-items/wi_1/dependencies", userTok, ""); code != http.StatusNotFound {
		t.Fatalf("nil lookup runtime recovery GET = %d, want 404", code)
	}
	// GET /nodes/probes requires admin flag.
	if code, _ := secDo(t, app, http.MethodGet, "/api/v1/nodes/probes", userTok, ""); code != http.StatusForbidden {
		t.Fatalf("non-admin GET /nodes/probes = %d, want 403", code)
	}
	if code, _ := secDo(t, app, http.MethodGet, "/api/v1/nodes/probes", adminTok, ""); code != http.StatusOK {
		t.Fatalf("admin GET /nodes/probes = %d, want 200", code)
	}
	// Legacy /admin/api/* records audit events (R1/R3).
	before := len(ledger.events)
	if code, _ := secDo(t, app, http.MethodGet, "/admin/api/runs", adminTok, ""); code != http.StatusOK {
		t.Fatalf("GET /admin/api/runs = %d, want 200", code)
	}
	if len(ledger.events) <= before {
		t.Fatalf("expected /admin/api/runs to append an audit ledger event (R1/R3), got %d -> %d", before, len(ledger.events))
	}
}

// LV-SEC-7: f21IsBlockedIP and validateWatcherWebhookURL block CGNAT 100.64.0.0/10,
// IPv6 ULA, userinfo, and .localhost.
func TestSSRFGuards_BlockCGNATAndIPv6ULA(t *testing.T) {
	blockedIPs := []string{
		"100.64.0.1",
		"100.127.255.254",
		"0.0.0.1",
		"224.0.0.1",
		"fc00::1",
		"fd12:3456::1",
	}
	for _, raw := range blockedIPs {
		ip := net.ParseIP(raw)
		if !f21IsBlockedIP(ip) {
			t.Fatalf("f21IsBlockedIP(%s) = false, want true", raw)
		}
		if err := validateWatcherWebhookURL("https://" + net.JoinHostPort(raw, "443") + "/hook"); err == nil {
			t.Fatalf("validateWatcherWebhookURL allowed blocked IP %s", raw)
		}
	}
	for _, u := range []string{
		"https://user:pass@metrics.example.com/hook",
		"https://sub.localhost/hook",
	} {
		if err := validateWatcherWebhookURL(u); err == nil {
			t.Fatalf("validateWatcherWebhookURL allowed unsafe URL %q", u)
		}
	}
}
