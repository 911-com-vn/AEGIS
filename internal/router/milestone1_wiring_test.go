package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/gofiber/fiber/v3"
)

func setupMilestone1TestApp(t *testing.T, runs cluster.RunStore) (*fiber.App, string) {
	t.Helper()
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, audit.NoopLedger{})

	if runs != nil {
		RegisterRoutes(app, api, nil, nil, nil, idp, audit.NoopLedger{}, nil, nil, nil, nil, runs)
	}
	RegisterSystemWiringRoutes(api, SystemWiringDeps{
		OAuthProxy:        NewOAuthProxyStore(),
		SkillLibrary:      worker.NewLocalSkillLibrary(t.TempDir()),
		BranchClaims:      workitem.NewBranchClaimRegistry(),
		Drain:             NewDrainController(),
		NodeRegistry:      cluster.NewRegistry(),
		RouteCache:        cluster.NewRouteCache(),
		Ed25519Configured: true,
		AccountCandidates: []budget.AccountCandidate{{AccountID: "acct_1"}},
		PersonaDir:        t.TempDir(),
	})

	tok, err := idp.IssueWithFlags(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_1"},
	}, []string{"agent.admin.console"})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return app, tok
}

func doJSON(t *testing.T, app *fiber.App, method, path, tok, body string) *http.Response {
	t.Helper()
	var buf *bytes.Buffer
	if body != "" {
		buf = bytes.NewBufferString(body)
	} else {
		buf = bytes.NewBuffer(nil)
	}
	req := httptest.NewRequest(method, path, buf)
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}
	return resp
}

func TestMilestone1NotificationsPresenceRetentionAndDrain(t *testing.T) {
	app, tok := setupMilestone1TestApp(t, nil)

	// 1. Notification levels: strict ('all'|'mentions'|'muted') -> 400 on invalid
	for _, bad := range []string{"none", "errors", "bogus"} {
		resp := doJSON(t, app, http.MethodPut, "/api/v1/agents/agt_1/notifications", tok, `{"level":"`+bad+`"}`)
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid level %q, got %d", bad, resp.StatusCode)
		}
	}
	for _, good := range []string{"all", "mentions", "muted"} {
		resp := doJSON(t, app, http.MethodPut, "/api/v1/agents/agt_1/notifications", tok, `{"level":"`+good+`"}`)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for valid level %q, got %d", good, resp.StatusCode)
		}
	}

	// 2. Presence: strict ('online'|'away'|'offline') -> 400 on invalid
	if resp := doJSON(t, app, http.MethodPut, "/api/v1/system/presence", tok, `{"state":"busy"}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid presence state, got %d", resp.StatusCode)
	}
	if resp := doJSON(t, app, http.MethodPut, "/api/v1/system/presence", tok, `{"state":"away","client_kind":"admin-console","active_run_id":"run_9"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid presence state, got %d", resp.StatusCode)
	}
	pResp := doJSON(t, app, http.MethodGet, "/api/v1/system/presence", tok, "")
	if pResp.StatusCode != http.StatusOK {
		t.Fatalf("GET presence status=%d", pResp.StatusCode)
	}
	var pOut struct {
		Items []PGOperatorPresence `json:"items"`
	}
	_ = json.NewDecoder(pResp.Body).Decode(&pOut)
	if len(pOut.Items) != 1 || pOut.Items[0].State != "away" || pOut.Items[0].ClientKind != "admin-console" || pOut.Items[0].ActiveRunID != "run_9" {
		t.Fatalf("unexpected presence items: %+v", pOut.Items)
	}

	// 3. Retention policies: ttl_hours > 0 + allowlist table_name
	if resp := doJSON(t, app, http.MethodPut, "/api/v1/system/retention/policies", tok, `{"table_name":"users; DROP TABLE","ttl_hours":24}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-allowlisted table, got %d", resp.StatusCode)
	}
	if resp := doJSON(t, app, http.MethodPut, "/api/v1/system/retention/policies", tok, `{"table_name":"webhook_call_history","ttl_hours":0}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for ttl_hours <= 0, got %d", resp.StatusCode)
	}
	if resp := doJSON(t, app, http.MethodPut, "/api/v1/system/retention/policies", tok, `{"table_name":"webhook_call_history","ttl_hours":48}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid retention policy, got %d", resp.StatusCode)
	}

	// 4. Drain toggle & live status
	dStart := doJSON(t, app, http.MethodPost, "/api/v1/system/drain", tok, `{"reason":"deploy"}`)
	if dStart.StatusCode != http.StatusOK {
		t.Fatalf("POST drain status=%d", dStart.StatusCode)
	}
	dGet := doJSON(t, app, http.MethodGet, "/api/v1/system/drain-status", tok, "")
	var drainSnap DrainStatusSnapshot
	_ = json.NewDecoder(dGet.Body).Decode(&drainSnap)
	if !drainSnap.Draining || drainSnap.Phase != HandoffDraining || drainSnap.Reason != "deploy" {
		t.Fatalf("unexpected drain status: %+v", drainSnap)
	}
	dStop := doJSON(t, app, http.MethodPost, "/api/v1/system/drain", tok, `{"draining":false}`)
	var drainOff DrainStatusSnapshot
	_ = json.NewDecoder(dStop.Body).Decode(&drainOff)
	if drainOff.Draining || drainOff.Phase != HandoffIdle {
		t.Fatalf("expected drain reset, got %+v", drainOff)
	}

	// 5. Ops status expanded contract
	opsResp := doJSON(t, app, http.MethodGet, "/api/v1/system/ops-status", tok, "")
	if opsResp.StatusCode != http.StatusOK {
		t.Fatalf("ops-status=%d", opsResp.StatusCode)
	}
	var ops map[string]any
	_ = json.NewDecoder(opsResp.Body).Decode(&ops)
	for _, key := range []string{
		"ops_pg_wired", "same_secret_ok", "workflow_dag_acyclic", "reconciled_settings",
		"readiness", "schema_check", "quota_groups", "perf_notices", "capacity", "ed25519_configured",
	} {
		if _, exists := ops[key]; !exists {
			t.Fatalf("missing key %q in ops-status", key)
		}
	}
}

func TestMilestone1SkillsBranchClaimsRunsSearchAndUtilities(t *testing.T) {
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{
		RunID: "run_alpha_1", TaskID: "tsk_1", WorkspaceID: "ws_1",
		Status: cluster.RunRunning, Lane: "fast", PromptPreview: "alpha deploy fix",
	})
	runs.SetRecord(cluster.RunRecord{
		RunID: "run_beta_2", TaskID: "tsk_1", WorkspaceID: "ws_1",
		Status: cluster.RunCompleted, Lane: "slow", PromptPreview: "beta unrelated",
	})
	app, tok := setupMilestone1TestApp(t, runs)

	// 1. Skills library: reject bad GitHub pin, publish & install, detect local modification
	if resp := doJSON(t, app, http.MethodPost, "/api/v1/skills/library", tok, `{"skill_id":"sk_1","content":"hi","source_repo":"org/repo","commit_sha":"notasha"}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unpinned commit SHA, got %d", resp.StatusCode)
	}
	pubResp := doJSON(t, app, http.MethodPost, "/api/v1/skills/library", tok, `{"skill_id":"sk_1","content":"skill-v1"}`)
	if pubResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on publish, got %d", pubResp.StatusCode)
	}
	instResp := doJSON(t, app, http.MethodPost, "/api/v1/skills/library/sk_1/install", tok, `{"agent_id":"agt_1","revision":1}`)
	if instResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on install, got %d", instResp.StatusCode)
	}
	conflictResp := doJSON(t, app, http.MethodPost, "/api/v1/skills/library/sk_1/install", tok, `{"agent_id":"agt_1","revision":1,"local_sha256":"dirty_hash"}`)
	if conflictResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on local modification conflict, got %d", conflictResp.StatusCode)
	}
	compatResp := doJSON(t, app, http.MethodGet, "/api/v1/skills/compatibility?engine=codex&skill_path=.claude/skills/foo&before=a,b&after=a", tok, "")
	if compatResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on compatibility, got %d", compatResp.StatusCode)
	}
	var compat struct {
		Warnings   []worker.SkillCompatibilityWarning `json:"warnings"`
		LostSkills []string                           `json:"lost_skills"`
	}
	_ = json.NewDecoder(compatResp.Body).Decode(&compat)
	if len(compat.Warnings) != 1 || len(compat.LostSkills) != 1 || compat.LostSkills[0] != "b" {
		t.Fatalf("unexpected compatibility output: %+v", compat)
	}

	// 2. Branch claims CRUD & conflict
	bcResp := doJSON(t, app, http.MethodPost, "/api/v1/branch-claims", tok, `{"repo":"org/aegis","branch":"feat/x","owner_run_id":"run_1"}`)
	if bcResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 on branch claim, got %d", bcResp.StatusCode)
	}
	var bcOut struct {
		Item PGBranchClaim `json:"item"`
	}
	_ = json.NewDecoder(bcResp.Body).Decode(&bcOut)
	if resp := doJSON(t, app, http.MethodPost, "/api/v1/branch-claims", tok, `{"repo":"org/aegis","branch":"feat/x","owner_run_id":"run_2"}`); resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 on branch claim conflict, got %d", resp.StatusCode)
	}
	if resp := doJSON(t, app, http.MethodDelete, "/api/v1/branch-claims/"+bcOut.Item.ID, tok, ""); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on branch claim delete, got %d", resp.StatusCode)
	}

	// 3. Runs search & optional cursor pagination
	srResp := doJSON(t, app, http.MethodGet, "/api/v1/runs/search?q=alpha", tok, "")
	if srResp.StatusCode != http.StatusOK {
		t.Fatalf("GET /runs/search status=%d", srResp.StatusCode)
	}
	var srOut struct {
		Items []map[string]any `json:"items"`
	}
	_ = json.NewDecoder(srResp.Body).Decode(&srOut)
	if len(srOut.Items) != 1 || srOut.Items[0]["id"] != "run_alpha_1" {
		t.Fatalf("unexpected runs search items: %+v", srOut.Items)
	}
	pgResp := doJSON(t, app, http.MethodGet, "/api/v1/runs?limit=1&offset=0", tok, "")
	var pgOut struct {
		Items      []map[string]any `json:"items"`
		Total      int              `json:"total"`
		NextCursor string           `json:"next_cursor"`
	}
	_ = json.NewDecoder(pgResp.Body).Decode(&pgOut)
	if len(pgOut.Items) != 1 || pgOut.Total != 2 || pgOut.NextCursor != "1" {
		t.Fatalf("unexpected paged runs output: %+v", pgOut)
	}

	// 4. Transfer export & validate
	expResp := doJSON(t, app, http.MethodGet, "/api/v1/system/transfer/export", tok, "")
	if expResp.StatusCode != http.StatusOK {
		t.Fatalf("GET transfer export=%d", expResp.StatusCode)
	}
	if resp := doJSON(t, app, http.MethodPost, "/api/v1/system/transfer/validate", tok, `{"manifest":{"version":"v1","total_bytes":1000},"free_bytes":1100}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for insufficient transfer space, got %d", resp.StatusCode)
	}
	if resp := doJSON(t, app, http.MethodPost, "/api/v1/system/transfer/validate", tok, `{"manifest":{"version":"v1","total_bytes":1000},"free_bytes":2000}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for sufficient transfer space, got %d", resp.StatusCode)
	}

	// 5. Workers import validate & persona
	if resp := doJSON(t, app, http.MethodPost, "/api/v1/workers/import/validate", tok, `{"source_path":"../secret"}`); resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for path traversal import, got %d", resp.StatusCode)
	}
	if resp := doJSON(t, app, http.MethodPost, "/api/v1/workers/import/validate", tok, `{"source_path":"workers/dev/worker.md"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for valid import path, got %d", resp.StatusCode)
	}
	if resp := doJSON(t, app, http.MethodPut, "/api/v1/workers/dev_1/persona", tok, `{"soul":"Be helpful","memory":"Prefers Go"}`); resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on PUT persona, got %d", resp.StatusCode)
	}
	persResp := doJSON(t, app, http.MethodGet, "/api/v1/workers/dev_1/persona", tok, "")
	var pers worker.PersonaFiles
	_ = json.NewDecoder(persResp.Body).Decode(&pers)
	if pers.Soul != "Be helpful" || pers.Memory != "Prefers Go" {
		t.Fatalf("unexpected persona: %+v", pers)
	}

	// 6. Memory review
	mrResp := doJSON(t, app, http.MethodPost, "/api/v1/knowledge/memory/review", tok, `{"turns_since_review":20,"markdown":"- Fact one <!-- a1 -->\n`+"```"+`\n- Ignored\n`+"```"+`","max_active":1}`)
	if mrResp.StatusCode != http.StatusOK {
		t.Fatalf("memory review status=%d", mrResp.StatusCode)
	}
	var mrOut struct {
		ShouldTrigger bool `json:"should_trigger"`
		Facts         []struct {
			Anchor string `json:"anchor"`
			Text   string `json:"text"`
		} `json:"facts"`
	}
	_ = json.NewDecoder(mrResp.Body).Decode(&mrOut)
	if !mrOut.ShouldTrigger || len(mrOut.Facts) != 1 || mrOut.Facts[0].Anchor != "a1" {
		t.Fatalf("unexpected memory review output: %+v", mrOut)
	}

	// 7. OAuth proxy tokens
	if resp := doJSON(t, app, http.MethodPost, "/api/v1/oauth/proxy/tokens/github", tok, `{"account_id":"acc1","access_token":"tok_abc","expires_in_seconds":300}`); resp.StatusCode != http.StatusCreated {
		t.Fatalf("POST oauth proxy token=%d", resp.StatusCode)
	}
	tokResp := doJSON(t, app, http.MethodGet, "/api/v1/oauth/proxy/tokens/github?account_id=acc1", tok, "")
	if tokResp.StatusCode != http.StatusOK {
		t.Fatalf("GET oauth proxy token=%d", tokResp.StatusCode)
	}
}

func TestMilestone1ACPPermissionReplyHook(t *testing.T) {
	prevReply := PermissionReplyHook
	defer func() { PermissionReplyHook = prevReply }()

	var gotDecision, gotOption, gotSubj string
	PermissionReplyHook = func(_ context.Context, a capability.Approval, decision, optionID, _ string) error {
		gotDecision = decision
		gotOption = optionID
		gotSubj, _ = a.Payload["reply_subject"].(string)
		return nil
	}

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	store := newStaff2MemApprovalStore()
	_ = store.Create(context.Background(), capability.Approval{
		ID:          "apr_perm_1",
		RunID:       "run_acp_1",
		PrincipalID: "node_1",
		WorkspaceID: "ws_1",
		Action:      "acp.permission:Bash",
		RiskClass:   capability.RiskWriteShared,
		State:       capability.ApprovalPending,
		ExpiresAt:   time.Now().Add(time.Hour),
		Payload:     map[string]any{"request_id": "perm_1", "reply_subject": "aegis.v1.ws_1.run.run_acp_1.permission.reply.perm_1"},
	})
	RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, nil)

	tok, _ := idp.IssueWithFlags(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}}, []string{"agent.admin.console"})
	resp := doJSON(t, app, http.MethodPost, "/api/v1/approvals/apr_perm_1/decision", tok, `{"decision":"approve","option_id":"allow_once","reason":"ok"}`)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("decision status=%d", resp.StatusCode)
	}
	if gotDecision != "approve" || gotOption != "allow_once" || !strings.Contains(gotSubj, "permission.reply.perm_1") {
		t.Fatalf("unexpected PermissionReplyHook call: decision=%q option=%q subj=%q", gotDecision, gotOption, gotSubj)
	}
}

type spyCancelNatsClient struct {
	published []string
}

func (s *spyCancelNatsClient) Publish(subject string, payload []byte) error {
	s.published = append(s.published, subject+":"+string(payload))
	return nil
}

func TestLegacyAdminApprovalsDecideACPGuard(t *testing.T) {
	prevReply := PermissionReplyHook
	prevClient := natsCancelClient
	defer func() {
		PermissionReplyHook = prevReply
		natsCancelClient = prevClient
	}()

	spyNats := &spyCancelNatsClient{}
	natsCancelClient = spyNats

	var gotReply string
	PermissionReplyHook = func(_ context.Context, a capability.Approval, decision, _, _ string) error {
		gotReply = a.ID + ":" + decision
		return nil
	}

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	app.Use(auth.RequireBearerHandler(idp))
	store := newStaff2MemApprovalStore()
	_ = store.Create(context.Background(), capability.Approval{
		ID:          "apr_legacy_perm_1",
		RunID:       "run_acp_legacy",
		PrincipalID: "node_1",
		WorkspaceID: "ws_1",
		Action:      "acp.permission:Bash",
		RiskClass:   capability.RiskWriteShared,
		State:       capability.ApprovalPending,
		ExpiresAt:   time.Now().Add(time.Hour),
		Payload:     map[string]any{"request_id": "perm_legacy_1", "reply_subject": "aegis.v1.ws_1.run.run_acp_legacy.permission.reply.perm_legacy_1"},
	})
	RegisterApprovalRoutesUI(app, store)
	tok, _ := idp.Issue(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}})

	req := httptest.NewRequest(http.MethodPost, "/admin/approvals/apr_legacy_perm_1/decide", bytes.NewBufferString("decision=deny&reason=no"))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil || (resp.StatusCode != http.StatusSeeOther && resp.StatusCode != http.StatusFound) {
		t.Fatalf("legacy decide status=%v err=%v", resp, err)
	}
	if loc := resp.Header.Get("Location"); loc != "/admin/approvals" {
		t.Fatalf("expected clean redirect /admin/approvals, got %q", loc)
	}
	if gotReply != "apr_legacy_perm_1:deny" {
		t.Fatalf("expected PermissionReplyHook on legacy decide, got %q", gotReply)
	}
	for _, pub := range spyNats.published {
		if strings.Contains(pub, ".run.cancel") {
			t.Fatalf("acp.permission deny must NOT emit run.cancel, published=%v", spyNats.published)
		}
	}
}

func TestRiskDestructiveNotAutoApprovedAndS7BlockedForAgents(t *testing.T) {
	prevAuto := ApprovalAutoPolicyHook
	defer func() { ApprovalAutoPolicyHook = prevAuto }()
	ApprovalAutoPolicyHook = func(_ context.Context, _ string, _ capability.RiskClass) bool { return true }

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	store := newStaff2MemApprovalStore()
	RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, nil)

	requesterTok, _ := idp.Issue(auth.Principal{ID: "agt_auto", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}})
	resp := doJSON(t, app, http.MethodPost, "/api/v1/approvals", requesterTok,
		`{"principal_id":"agt_auto","workspace_id":"ws_1","action":"db.drop","risk_class":"destructive"}`)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}
	var ap capability.Approval
	_ = json.NewDecoder(resp.Body).Decode(&ap)
	if ap.State != capability.ApprovalPending {
		t.Fatalf("RiskDestructive must NEVER be auto-approved, got state=%q", ap.State)
	}

	// S7: agent principal without agent.approve.write.shared must be forbidden from approving destructive.
	agentTok, _ := idp.Issue(auth.Principal{ID: "agt_reviewer", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}})
	decReq := httptest.NewRequest(http.MethodPost, "/api/v1/approvals/"+ap.ID+"/decision",
		bytes.NewBufferString(`{"decision":"approve","reason":"try"}`))
	decReq.Header.Set("Authorization", "Bearer "+agentTok)
	decReq.Header.Set("Content-Type", "application/json")
	decReq.Header.Set("X-Aegis-Principal-Kind", "agent")
	decResp, err := app.Test(decReq)
	if err != nil {
		t.Fatalf("decision request failed: %v", err)
	}
	if decResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 S7 guard for RiskDestructive, got %d", decResp.StatusCode)
	}
}
