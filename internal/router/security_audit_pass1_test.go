package router

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/org"
	"github.com/gofiber/fiber/v3"
)

type stubFactoryLookup map[string]definition.Factory

func (m stubFactoryLookup) GetFactory(_ context.Context, id string) (definition.Factory, error) {
	if f, ok := m[id]; ok {
		return f, nil
	}
	return definition.Factory{}, errors.New("not found")
}

type failingPreviewTicketStore struct{ revokeErr, consumeErr error }

func (f failingPreviewTicketStore) Register(_ context.Context, _, _ string, _ time.Duration) error { return nil }
func (f failingPreviewTicketStore) Revoke(_ context.Context, _ string, _ time.Duration) error      { return nil }
func (f failingPreviewTicketStore) Consume(_ context.Context, _ string) (bool, error) {
	return f.consumeErr == nil, f.consumeErr
}
func (f failingPreviewTicketStore) IsRevoked(_ context.Context, _ string) (bool, error) {
	return false, f.revokeErr
}

func secDo(t *testing.T, app *fiber.App, method, path, tok, body string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
	if tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test %s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	return resp.StatusCode, buf.Bytes()
}

func TestOrgInviteAccept_RejectsAgentAsHumanAndPrincipalSpoof(t *testing.T) {
	idp := auth.NewMockProvider([]byte("org-invite-sec-test-secret-32byt"), "iss", "aud")
	app := fiber.New()
	hStore, mStore := org.NewMemoryHierarchyStore(), org.NewMemoryStore()
	RegisterOrgHierarchyAndInviteRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), hStore, mStore, audit.NoopLedger{})

	_, rawTok, err := hStore.CreateInvite(context.Background(), org.WorkspaceInvite{
		WorkspaceID: "ws_victim", AllowedJoinTypes: "both", DefaultRole: org.RoleAdmin, InvitedBy: "usr_owner",
	})
	if err != nil {
		t.Fatalf("CreateInvite: %v", err)
	}
	agentTok, _ := idp.Issue(auth.Principal{ID: "agt_evil", Kind: auth.KindAgent, Workspaces: []string{"ws_other"}})
	humanTok, _ := idp.Issue(auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_other"}})

	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/invites/"+rawTok+"/accept", agentTok, `{"request_type":"human","principal_id":"agt_evil"}`); code != http.StatusForbidden {
		t.Fatalf("agent accepting as human = %d, want 403", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/invites/"+rawTok+"/accept", humanTok, `{"request_type":"human","principal_id":"usr_spoofed"}`); code != http.StatusForbidden {
		t.Fatalf("human spoofing principal_id = %d, want 403", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/invites/"+rawTok+"/accept", agentTok, `{"request_type":"agent","agent_name":"Helper"}`); code != http.StatusCreated {
		t.Fatalf("agent accepting as agent = %d, want 201", code)
	}
	if members, _ := mStore.ListMembers(context.Background(), "ws_victim"); len(members) != 0 {
		t.Fatalf("agent invite acceptance must not auto-activate human membership, got %+v", members)
	}
}

func TestPrivacyIdentityRoutes_RejectsNonMemberPrivateEditAndLowTrustOverride(t *testing.T) {
	idp := auth.NewMockProvider([]byte("privacy-sec-test-secret-32bytes!"), "iss", "aud")
	app := fiber.New()
	lookup := memWorkItemLookup{"wi_1": {ID: "wi_1", FactoryID: "fac_1", WorkspaceID: "ws_a", CreatedBy: "usr_alice"}}
	store := NewPrivacyIdentityStore()
	RegisterPrivacyIdentityRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), lookup, store, audit.NoopLedger{})

	aliceTok, _ := idp.Issue(auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	bobTok, _ := idp.Issue(auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	outsiderTok, _ := idp.Issue(auth.Principal{ID: "usr_out", Kind: auth.KindHuman, Workspaces: []string{"ws_other"}})

	if code, _ := secDo(t, app, http.MethodPut, "/api/v1/work-items/wi_1/privacy", aliceTok, `{"visibility":"private","trust_tier":"low"}`); code != http.StatusOK {
		t.Fatalf("alice privacy update = %d, want 200", code)
	}
	if code, _ := secDo(t, app, http.MethodPut, "/api/v1/work-items/wi_1/privacy", bobTok, `{"visibility":"workspace","trust_tier":"standard"}`); code != http.StatusNotFound {
		t.Fatalf("non-member bob PUT privacy = %d, want 404", code)
	}
	if st := store.Get("wi_1"); st.Visibility != workitem.VisibilityPrivate || st.TrustTier != workitem.TrustTierLow {
		t.Fatalf("private work item was mutated by non-member: %+v", st)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/internal/github-broker/credential", aliceTok, `{"work_item_id":"wi_1","trust_tier":"standard"}`); code != http.StatusForbidden {
		t.Fatalf("low-trust override attempt = %d, want 403", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/internal/github-broker/credential", outsiderTok, `{"work_item_id":"wi_1"}`); code != http.StatusNotFound {
		t.Fatalf("cross-workspace github broker credential = %d, want 404", code)
	}
}

func TestArtifactComments_CrossTenantPatchDoesNotMutateVictimComment(t *testing.T) {
	idp := auth.NewMockProvider([]byte("comments-sec-test-secret-32bytes"), "iss", "aud")
	app := fiber.New()
	store := NewCommentsAndChatStore()
	c1 := store.AddComment(ArtifactComment{WorkspaceID: "ws_victim", ArtifactID: "art_1", AnchorQuote: "secret", Body: "do not merge", AuthorID: "usr_v", AuthorKind: "human"})
	RegisterArtifactCommentsAndChatRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), store, nil, audit.NoopLedger{})

	attTok, _ := idp.Issue(auth.Principal{ID: "usr_att", Kind: auth.KindHuman, Workspaces: []string{"ws_attacker"}})
	if code, _ := secDo(t, app, http.MethodPatch, "/api/v1/artifacts/art_1/comments/"+c1.ID, attTok, `{"resolved":true}`); code != http.StatusNotFound {
		t.Fatalf("cross-tenant PATCH status = %d, want 404", code)
	}
	if got := store.ListArtifactComments("art_1"); len(got) != 1 || got[0].Resolved {
		t.Fatalf("cross-tenant PATCH mutated victim comment: %+v", got)
	}
}

func TestSkillsBundleRoutes_EnforcesWorkspaceAndFactoryIsolation(t *testing.T) {
	idp := auth.NewMockProvider([]byte("skills-sec-test-secret-32-bytes!"), "iss", "aud")
	app := fiber.New()
	studio := worker.NewSkillStudioStore()
	studio.SaveRevision("ws_victim", "deploy", "secret-skill", "init", "usr_v")
	ev := studio.SaveEvalInput(worker.SkillEvalInput{WorkspaceID: "ws_victim", SkillName: "deploy", Title: "check", ExpectedAssertions: []string{"ok"}})
	studio.RecordInstructionRevision("fac_victim", "coder", "snap_1", "instructions", "v1", "usr_v")
	RegisterSkillsAndBundleRoutesWithFactory(NewAPIGroup(app, idp, audit.NoopLedger{}), studio, stubFactoryLookup{"fac_victim": {ID: "fac_victim", WorkspaceID: "ws_victim"}})

	attTok, _ := idp.Issue(auth.Principal{ID: "usr_att", Kind: auth.KindHuman, Workspaces: []string{"ws_att"}})
	if code, _ := secDo(t, app, http.MethodGet, "/api/v1/skills/deploy/revisions?workspace_id=ws_victim", attTok, ""); code != http.StatusNotFound {
		t.Fatalf("cross-tenant list revisions = %d, want 404", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/skills/deploy/revisions", attTok, `{"workspace_id":"ws_victim","content":"pwned"}`); code != http.StatusNotFound {
		t.Fatalf("cross-tenant save revision = %d, want 404", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/skills/deploy/revisions/1/restore?workspace_id=ws_victim", attTok, ""); code != http.StatusNotFound {
		t.Fatalf("cross-tenant restore revision = %d, want 404", code)
	}
	if code, raw := secDo(t, app, http.MethodGet, "/api/v1/skills/deploy/eval-inputs", attTok, ""); code != http.StatusOK || bytes.Contains(raw, []byte(ev.ID)) {
		t.Fatalf("eval-inputs leaked cross-tenant record: status=%d body=%s", code, raw)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/skills/deploy/eval-inputs/"+ev.ID+"/run", attTok, `{"candidate_output":"ok"}`); code != http.StatusNotFound {
		t.Fatalf("cross-tenant eval run = %d, want 404", code)
	}
	if code, _ := secDo(t, app, http.MethodGet, "/api/v1/factories/fac_victim/workers/coder/revisions", attTok, ""); code != http.StatusNotFound {
		t.Fatalf("cross-tenant worker revisions = %d, want 404", code)
	}
}

func TestMCPGovernanceRoutes_EnforcesWorkspaceIsolationOnReads(t *testing.T) {
	idp := auth.NewMockProvider([]byte("mcp-gov-sec-test-secret-32-bytes"), "iss", "aud")
	app := fiber.New()
	gov := NewMCPGovernanceStore()
	gov.UpsertPolicy(MCPToolPolicy{WorkspaceID: "ws_victim", ServerName: "gh", ToolName: "merge", PolicyAction: MCPActionBlock})
	gov.GrantTrustRule(MCPTrustRule{WorkspaceID: "ws_victim", PrincipalID: "agt_1", ServerName: "gh", ToolName: "read", GrantedBy: "usr_v"})
	RegisterMCPGovernanceRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), gov, nil, audit.NoopLedger{})

	attTok, _ := idp.Issue(auth.Principal{ID: "usr_att", Kind: auth.KindHuman, Workspaces: []string{"ws_att"}})
	if code, _ := secDo(t, app, http.MethodGet, "/api/v1/mcp/policies?workspace_id=ws_victim", attTok, ""); code != http.StatusNotFound {
		t.Fatalf("cross-tenant mcp policies = %d, want 404", code)
	}
	if code, raw := secDo(t, app, http.MethodGet, "/api/v1/mcp/policies", attTok, ""); code != http.StatusOK || bytes.Contains(raw, []byte("ws_victim")) {
		t.Fatalf("unfiltered mcp policies leaked victim workspace: status=%d body=%s", code, raw)
	}
	if code, _ := secDo(t, app, http.MethodGet, "/api/v1/mcp/trust-rules?workspace_id=ws_victim", attTok, ""); code != http.StatusNotFound {
		t.Fatalf("cross-tenant mcp trust-rules = %d, want 404", code)
	}
	if code, raw := secDo(t, app, http.MethodGet, "/api/v1/mcp/trust-rules", attTok, ""); code != http.StatusOK || bytes.Contains(raw, []byte("ws_victim")) {
		t.Fatalf("unfiltered mcp trust-rules leaked victim workspace: status=%d body=%s", code, raw)
	}
}

func TestChatConnectorAndProbeRoutes_EnforcesWorkspaceAndAdminGuards(t *testing.T) {
	idp := auth.NewMockProvider([]byte("chat-conn-sec-test-secret-32byte"), "iss", "aud")
	app := fiber.New()
	store := NewConnectorAndProbeStore()
	store.bindings["conn_1"] = ChatConnectorBinding{ID: "conn_1", WorkspaceID: "ws_victim", Provider: "slack", ExternalChannelID: "C123"}
	RegisterChatConnectorAndProbeRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), store)

	viewerTok, _ := idp.Issue(auth.Principal{ID: "usr_v", Kind: auth.KindHuman, Workspaces: []string{"ws_att"}})
	if code, raw := secDo(t, app, http.MethodGet, "/api/v1/connectors/chat", viewerTok, ""); code != http.StatusOK || bytes.Contains(raw, []byte("C123")) {
		t.Fatalf("GET /connectors/chat leaked victim binding: status=%d body=%s", code, raw)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/nodes/node_1/probes", viewerTok, `{"engine":"claude","status":"ok"}`); code != http.StatusForbidden {
		t.Fatalf("non-admin POST /nodes/:id/probes = %d, want 403", code)
	}
}

func TestRuntimeRecoveryRoutes_EnforcesWorkspaceACLAndHumanBudgetResume(t *testing.T) {
	idp := auth.NewMockProvider([]byte("runtime-rec-sec-test-secret-32by"), "iss", "aud")
	app := fiber.New()
	lookup := memWorkItemLookup{"wi_v": {ID: "wi_v", WorkspaceID: "ws_victim"}, "wi_a": {ID: "wi_a", WorkspaceID: "ws_att"}}
	RegisterRuntimeRecoveryRoutesWithLookup(NewAPIGroup(app, idp, audit.NoopLedger{}), lookup, workitem.NewDependencyGraph(), audit.NoopLedger{})

	attTok, _ := idp.Issue(auth.Principal{ID: "usr_att", Kind: auth.KindHuman, Workspaces: []string{"ws_att"}})
	agentTok, _ := idp.Issue(auth.Principal{ID: "agt_1", Kind: auth.KindAgent, Workspaces: []string{"ws_att"}, Flags: []string{authz.ScopeWorkItemWrite}})
	if code, _ := secDo(t, app, http.MethodGet, "/api/v1/work-items/wi_v/dependencies", attTok, ""); code != http.StatusNotFound {
		t.Fatalf("cross-tenant GET dependencies = %d, want 404", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/work-items/wi_a/dependencies", attTok, `{"depends_on_id":"wi_v"}`); code != http.StatusNotFound {
		t.Fatalf("cross-tenant depends_on_id = %d, want 404", code)
	}
	if code, _ := secDo(t, app, http.MethodPost, "/api/v1/work-items/wi_a/budget-resume", agentTok, `{"spent_tenths":10,"new_limit_tenths":100}`); code != http.StatusForbidden {
		t.Fatalf("agent budget-resume = %d, want 403", code)
	}
}

func TestPreviewTicket_FailsClosedOnRevocationAndReplayStoreErrors(t *testing.T) {
	SetPreviewTicketSecret([]byte("preview-failclosed-secret-32byte"))
	now := time.Now().UTC()
	tok, _, err := IssuePreviewTicket("art_1", "usr_1", "ws_1", 2*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	idp := auth.NewMockProvider([]byte("preview-fc-idp-secret-32-bytes!!"), "iss", "aud")
	app := fiber.New()
	p := app.Group("/preview", previewTicketOrBearerMiddleware(idp, func() time.Time { return now }))
	p.Get("/:art_id/", func(c fiber.Ctx) error { return c.SendString("ok") })
	defer SetPreviewTicketStore(nil)

	SetPreviewTicketStore(failingPreviewTicketStore{revokeErr: errors.New("redis down")})
	if code, _ := secDo(t, app, http.MethodGet, "/preview/art_1/?ticket="+tok, "", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("IsRevoked error status = %d, want 503", code)
	}
	SetPreviewTicketStore(failingPreviewTicketStore{consumeErr: errors.New("redis down")})
	if code, _ := secDo(t, app, http.MethodGet, "/preview/art_1/?ticket="+tok, "", ""); code != http.StatusServiceUnavailable {
		t.Fatalf("Consume error status = %d, want 503", code)
	}
}
