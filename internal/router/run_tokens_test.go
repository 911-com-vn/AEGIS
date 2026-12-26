package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/gofiber/fiber/v3"
)

// runTokenRig is the gateway's MCP surface with run tokens and a policy gate.
type runTokenRig struct {
	*mcpRig
	tokens *RunTokens
	store  *consumingStore
}

func newRunTokenRig(t *testing.T, policy *approval.PolicyConfig) *runTokenRig {
	t.Helper()
	r := &runTokenRig{mcpRig: newMCPRig(t), store: &consumingStore{memoryApprovalStore: newMemoryApprovalStore(), used: map[string]bool{}}}
	r.tokens = NewRunTokens([]byte("0123456789abcdef0123456789abcdef"), r.runs)
	r.app = fiber.New()
	idp := r.tokens.Provider(r.idp)
	RegisterMCPRoutes(r.app, r.hub, idp, nil)
	RegisterMCPToolRoutesWithPolicy(r.app, idp, NewF6MCPRegistry(RunTools{
		Service: &RunService{Runs: r.runs, Queue: r.queue, Idem: idempotency.NewInMemoryStore(time.Hour),
			Ledger: r.ledger, Knowledge: knowledge.Noop{}, Budget: r.budget},
		Hub: r.hub, Cycles: budget.NewInMemoryCycleDetector(),
	}), NewPolicyGate(policy, r.store, r.ledger, nil))
	return r
}

var allowAll = &approval.PolicyConfig{Rules: []approval.PermissionRule{{Name: "all", Tool: "*", Decision: approval.DecisionAllow}}}

func (r *runTokenRig) start(id, startedBy string) {
	r.runs.SetRecord(cluster.RunRecord{RunID: id, TaskID: "tsk_" + id, WorkspaceID: "ws_1", Status: cluster.RunRunning, StartedBy: startedBy})
}

func (r *runTokenRig) token(t *testing.T, runID string) string {
	t.Helper()
	tok, err := r.tokens.Issue(runID)
	if err != nil {
		t.Fatalf("token of %s: %v", runID, err)
	}
	return tok
}

func (r *runTokenRig) post(t *testing.T, tok, path, body string) *http.Response {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := r.app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (r *runTokenRig) as(t *testing.T, runID, tool, args string) (int, map[string]any) {
	t.Helper()
	return decodeMCP(t, r.post(t, r.token(t, runID), "/mcp/tools/"+tool, args))
}

func TestRunTokenDecidesTheParentRun(t *testing.T) {
	r := newRunTokenRig(t, allowAll)
	r.start("run_ROOT", "usr_h")
	r.start("run_OTHER", "usr_h")

	code, out := r.as(t, "run_ROOT", "aegis_dispatch", `{"prompt":"a"}`)
	child, _ := out["run_id"].(string)
	if rec, _ := r.runs.Record(child); code != 200 || rec.TaskID != "tsk_run_ROOT" || rec.ParentRunID != "run_ROOT" || rec.StartedBy != "agt_run_root" {
		t.Fatalf("child = %d %v %+v", code, out, rec)
	}
	if code, out := r.as(t, "run_ROOT", "aegis_dispatch", `{"prompt":"b","parent_run_id":"run_OTHER"}`); code != 403 {
		t.Fatalf("another parent = %d %v", code, out)
	}
	if code, out := r.as(t, "run_ROOT", "aegis_dispatch", `{"prompt":"b","workspace_id":"ws_2"}`); code != 404 {
		t.Fatalf("another workspace = %d %v", code, out)
	}
	if code, out := r.as(t, "run_ROOT", "aegis_await", `{"run_id":"run_ROOT","timeout_ms":0}`); code != 400 {
		t.Fatalf("await self = %d %v", code, out)
	}
	for i := 2; i < mcpMaxRunsPerTask; i++ {
		if code, out := r.as(t, "run_ROOT", "aegis_dispatch", fmt.Sprintf(`{"prompt":"step %d"}`, i)); code != 200 {
			t.Fatalf("run %d = %d %v", i, code, out)
		}
	}
	if code, out := r.as(t, "run_ROOT", "aegis_dispatch", `{"prompt":"one too many"}`); code != 429 {
		t.Fatalf("over the limit = %d %v", code, out)
	}
}

func TestDelegationDepthIsLimited(t *testing.T) {
	r := newRunTokenRig(t, allowAll)
	r.start("run_d0", "usr_h")
	id := "run_d0"
	for depth := 1; depth <= mcpMaxDepth; depth++ {
		code, out := r.as(t, id, "aegis_dispatch", fmt.Sprintf(`{"prompt":"level %d"}`, depth))
		if code != 200 {
			t.Fatalf("depth %d = %d %v", depth, code, out)
		}
		id = out["run_id"].(string)
	}
	if code, out := r.as(t, id, "aegis_dispatch", `{"prompt":"too deep"}`); code != 409 || out["reason"] != "depth" {
		t.Fatalf("too deep = %d %v", code, out)
	}
	// A caller outside any run cannot go deeper either.
	if code, out := r.call(t, mcpHuman, "aegis_dispatch", fmt.Sprintf(`{"prompt":"x","parent_run_id":%q}`, id)); code != 409 || out["reason"] != "depth" {
		t.Fatalf("declared parent = %d %v", code, out)
	}
}

func TestRunTokenCancelsOnlyItsOwnSubtree(t *testing.T) {
	r := newRunTokenRig(t, allowAll)
	r.start("run_root", "agt_a")
	add := func(id, parent string) {
		r.runs.SetRecord(cluster.RunRecord{RunID: id, TaskID: "tsk_run_root", WorkspaceID: "ws_1", Status: cluster.RunRunning, StartedBy: "agt_a", ParentRunID: parent})
	}
	add("run_a", "run_root")
	add("run_b", "run_root")
	add("run_a1", "run_a")
	for _, c := range []struct {
		by, target string
		want       int
	}{{"run_a", "run_b", 403}, {"run_a", "run_root", 403}, {"run_a", "run_a", 403}, {"run_root", "run_a1", 200}, {"run_root", "run_b", 200}} {
		if code, out := r.as(t, c.by, "aegis_cancel", fmt.Sprintf(`{"run_id":%q}`, c.target)); code != c.want {
			t.Errorf("%s cancels %s = %d %v, want %d", c.by, c.target, code, out, c.want)
		}
	}
}

func TestRunTokenStopsWorking(t *testing.T) {
	r := newRunTokenRig(t, allowAll)
	r.start("run_1", "usr_h")
	r.start("run_2", "usr_h")
	tok := r.token(t, "run_1")
	list := func(tok string) int { return r.post(t, tok, "/mcp/tools/aegis_list_runs", `{}`).StatusCode }
	if got := list(tok); got != 200 {
		t.Fatalf("live = %d", got)
	}
	_, sig, _ := strings.Cut(tok, ".")
	otherKey, _ := NewRunTokens([]byte("another key"), r.runs).Issue("run_1")
	for _, bad := range []string{"art_run_2." + sig, "art_run_1.", "art_run_1", "art_.", otherKey} {
		if got := list(bad); got != 401 {
			t.Errorf("%q = %d", bad, got)
		}
	}
	// Suspending whoever started the run stops its agent as well.
	SetPrincipalSuspended("usr_h", true)
	got := list(tok)
	SetPrincipalSuspended("usr_h", false)
	if got != 401 {
		t.Errorf("suspended starter = %d", got)
	}
	// The node may only be out of touch.
	r.runs.Set("run_1", cluster.RunOrphaned)
	if got := list(tok); got != 200 {
		t.Errorf("orphaned = %d", got)
	}
	r.runs.Set("run_1", cluster.RunCompleted)
	if got := list(tok); got != 401 {
		t.Errorf("ended = %d", got)
	}
	// Only the MCP routes know these tokens.
	if _, err := r.idp.Verify(t.Context(), r.token(t, "run_2")); err == nil {
		t.Error("the REST provider accepted a run token")
	}
	r.runs.SetRecord(cluster.RunRecord{RunID: "run_old", WorkspaceID: "ws_1", Status: cluster.RunRunning, StartedBy: "usr_h", CreatedAt: time.Now().Add(-25 * time.Hour)})
	r.runs.SetRecord(cluster.RunRecord{RunID: "run_unknown", WorkspaceID: "ws_1", Status: cluster.RunRunning})
	r.runs.SetRecord(cluster.RunRecord{RunID: "run_lostparent", WorkspaceID: "ws_1", Status: cluster.RunRunning, StartedBy: "agt_run_x", ParentRunID: "run_x"})
	for _, id := range []string{"run_old", "run_unknown", "run_lostparent", "run_missing"} {
		if _, err := r.tokens.Issue(id); err == nil {
			t.Errorf("%s got a token", id)
		}
	}
}

func TestStarterDeniedAToolIsDeniedInsideTheRun(t *testing.T) {
	r := newRunTokenRig(t, allowAll)
	r.start("run_1", "usr_h")
	prev := MCPAccessCheckHook
	MCPAccessCheckHook = func(_ context.Context, id, tool string) bool { return id != "usr_h" || tool != "aegis_dispatch" }
	t.Cleanup(func() { MCPAccessCheckHook = prev })
	if code, _ := r.as(t, "run_1", "aegis_dispatch", `{"prompt":"x"}`); code != 403 {
		t.Fatalf("dispatch = %d", code)
	}
	if code, _ := r.as(t, "run_1", "aegis_list_runs", `{}`); code != 200 {
		t.Fatalf("list = %d", code)
	}
}

func (r *runTokenRig) rpc(t *testing.T, tok, method, params string) (int, map[string]any) {
	t.Helper()
	resp := r.post(t, tok, "/mcp", fmt.Sprintf(`{"jsonrpc":"2.0","id":7,"method":%q,"params":%s}`, method, params))
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatalf("%s: %d %s", method, resp.StatusCode, raw)
	}
	return resp.StatusCode, out
}

// The whole path an agent takes: the starter of a run may approve what its
// agent asks for, and the approved call then runs once.
func TestMCPProtocolWithApproval(t *testing.T) {
	r := newRunTokenRig(t, approval.DefaultPolicyConfig())
	r.start("run_1", "usr_h")
	tok := r.token(t, "run_1")
	if _, out := r.rpc(t, tok, "initialize", `{"protocolVersion":"2025-06-18"}`); out["result"].(map[string]any)["protocolVersion"] != "2025-06-18" {
		t.Fatalf("initialize = %v", out)
	}
	_, out := r.rpc(t, tok, "tools/list", `{}`)
	for _, v := range out["result"].(map[string]any)["tools"].([]any) {
		tool := v.(map[string]any)
		_, has := tool["inputSchema"].(map[string]any)["properties"].(map[string]any)["approval_id"]
		if want := tool["name"] == "aegis_dispatch" || tool["name"] == "aegis_cancel"; has != want {
			t.Errorf("%v offers approval_id = %v", tool["name"], has)
		}
	}
	call := func(args string) (string, bool) {
		t.Helper()
		_, out := r.rpc(t, tok, "tools/call", `{"name":"aegis_dispatch","arguments":`+args+`}`)
		res := out["result"].(map[string]any)
		return res["content"].([]any)[0].(map[string]any)["text"].(string), res["isError"].(bool)
	}
	text, isErr := call(`{"prompt":"x"}`)
	if !isErr || len(r.store.items) != 1 || len(r.queue.tasks) != 0 {
		t.Fatalf("first call = %q %v %v", text, isErr, r.store.items)
	}
	var a capability.Approval
	for _, a = range r.store.items {
	}
	if !strings.Contains(text, a.ID) || a.PrincipalID != "agt_run_1" || a.RunID != "run_1" {
		t.Fatalf("approval = %+v", a)
	}
	if err := AuthorizeDecision(mcpHuman, a); err != nil {
		t.Fatalf("the starter cannot approve: %v", err)
	}
	if DenialStopsRun(a) {
		t.Error("refusing one tool call would stop the whole run")
	}
	a.State = capability.ApprovalApproved
	if err := r.store.Update(t.Context(), a); err != nil {
		t.Fatal(err)
	}
	again := fmt.Sprintf(`{"prompt":"x","approval_id":%q}`, a.ID)
	if text, isErr := call(again); isErr || len(r.queue.tasks) != 1 {
		t.Fatalf("approved call = %q", text)
	}
	if text, isErr := call(again); !isErr || len(r.queue.tasks) != 1 {
		t.Fatalf("second use = %q", text)
	}
}

func TestMCPProtocolErrors(t *testing.T) {
	r := newRunTokenRig(t, allowAll)
	r.start("run_1", "usr_h")
	tok := r.token(t, "run_1")
	for body, want := range map[string]int{
		`{`: 400, `[]`: 400, `{"id":1,"method":"ping"}`: 400,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`: 202,
	} {
		if got := r.post(t, tok, "/mcp", body).StatusCode; got != want {
			t.Errorf("%s = %d, want %d", body, got, want)
		}
	}
	if got := r.post(t, "nope", "/mcp", `{"jsonrpc":"2.0","id":1,"method":"ping"}`).StatusCode; got != 401 {
		t.Errorf("no token = %d", got)
	}
	if _, out := r.rpc(t, tok, "server/discover", `{}`); out["error"].(map[string]any)["code"] != float64(rpcNoMethod) {
		t.Errorf("unknown method = %v", out)
	}
	if _, out := r.rpc(t, tok, "tools/call", `{"name":"aegis_nope"}`); out["result"].(map[string]any)["isError"] != true {
		t.Errorf("unknown tool = %v", out)
	}
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	if resp, err := r.app.Test(req); err != nil || resp.StatusCode != 405 {
		t.Errorf("GET = %v %v", resp, err)
	}
}

// The ledger names the human behind a nested run, not the agent in between.
func TestRunStarterIsTheRootStarter(t *testing.T) {
	runs := cluster.NewRunStateStore()
	runStarters = runs
	t.Cleanup(func() { runStarters = nil })
	runs.SetRecord(cluster.RunRecord{RunID: "run_1", WorkspaceID: "ws_1", StartedBy: "usr_h"})
	runs.SetRecord(cluster.RunRecord{RunID: "run_2", WorkspaceID: "ws_1", StartedBy: "agt_run_1", ParentRunID: "run_1"})
	if got := runStarter(capability.Approval{RunID: "run_2", WorkspaceID: "ws_1"}); got != "usr_h" {
		t.Fatalf("starter = %q", got)
	}
}

var _ auth.IdentityProvider = runTokenProvider{}
