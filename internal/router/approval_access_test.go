package router

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

func TestCreateApprovalAccess(t *testing.T) {
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{RunID: "run_b", WorkspaceID: "ws_b", Status: cluster.RunRunning})
	runStarters = runs
	t.Cleanup(func() { runStarters = nil })
	for name, register := range map[string]func(fiber.Router, ApprovalStore){
		"baseline": func(api fiber.Router, s ApprovalStore) { RegisterApprovalRoutes(api, s, audit.NoopLedger{}) },
		"with deps": func(api fiber.Router, s ApprovalStore) {
			RegisterApprovalRoutesWithDeps(api, s, approval.NewInMemoryStore(time.Hour), nil, nil, audit.NoopLedger{})
		},
	} {
		t.Run(name, func(t *testing.T) {
			app := fiber.New()
			idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
			store := newMemoryApprovalStore()
			register(NewAPIGroup(app, idp, audit.NoopLedger{}), store)
			tok, err := idp.Issue(auth.Principal{ID: "agt_a", Kind: auth.KindAgent, Workspaces: []string{"ws_a"}})
			if err != nil {
				t.Fatal(err)
			}
			for body, want := range map[string]int{
				`{"workspace_id":"ws_b","action":"git.push","risk_class":"write.shared"}`:                  http.StatusForbidden,
				`{"workspace_id":"ws_a","run_id":"run_b","action":"git.push","risk_class":"write.shared"}`: http.StatusNotFound,
				`{"workspace_id":"ws_a","action":"mcp.tool","risk_class":"write.local"}`:                   http.StatusForbidden,
				`{"workspace_id":"ws_a","action":"acp.permission:bash","risk_class":"write.local"}`:        http.StatusForbidden,
			} {
				if resp := doJSON(t, app, http.MethodPost, "/api/v1/approvals", tok, body); resp.StatusCode != want {
					t.Errorf("%s: %d want %d", body, resp.StatusCode, want)
				}
			}
			if len(store.items) != 0 {
				t.Errorf("stored %d refused approvals", len(store.items))
			}
			if resp := doJSON(t, app, http.MethodPost, "/api/v1/approvals", tok, `{"workspace_id":"ws_a","action":"git.push","risk_class":"write.shared"}`); resp.StatusCode != http.StatusCreated {
				t.Errorf("own workspace: %d want 201", resp.StatusCode)
			}
		})
	}
}

func TestApprovalIdempotencyKeyIsPerCaller(t *testing.T) {
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	RegisterApprovalRoutesWithDeps(NewAPIGroup(app, idp, audit.NoopLedger{}), newMemoryApprovalStore(), approval.NewInMemoryStore(time.Hour), nil, nil, audit.NoopLedger{})
	post := func(id, ws string) string {
		tok, err := idp.Issue(auth.Principal{ID: id, Kind: auth.KindHuman, Workspaces: []string{ws}})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v1/approvals", strings.NewReader(fmt.Sprintf(`{"workspace_id":%q,"action":"git.push","risk_class":"write.shared"}`, ws)))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Idempotency-Key", "same-key")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	first := post("usr_a", "ws_a")
	if again := post("usr_a", "ws_a"); again != first {
		t.Errorf("replay differs: %s", again)
	}
	if other := post("usr_b", "ws_b"); strings.Contains(other, "usr_a") || !strings.Contains(other, "usr_b") {
		t.Errorf("usr_b got usr_a's approval: %s", other)
	}
}

type consumingStore struct {
	*memoryApprovalStore
	mu   sync.Mutex
	used map[string]bool
}

func (s *consumingStore) Get(ctx context.Context, id string) (capability.Approval, error) {
	a, err := s.memoryApprovalStore.Get(ctx, id)
	if err != nil {
		return a, approval.ErrApprovalNotFound
	}
	return a, nil
}

func (s *consumingStore) Consume(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.used[id] {
		return approval.ErrApprovalConflict
	}
	s.used[id] = true
	return nil
}

// An approved tool call runs once, for the same caller and arguments only.
func TestApprovedMCPCallRunsOnce(t *testing.T) {
	store := &consumingStore{memoryApprovalStore: newMemoryApprovalStore(), used: map[string]bool{}}
	ledger := &chainLedger{}
	ran := 0
	reg := NewMCPRegistry()
	reg.Register(MCPTool{Name: "write_it"}, func(context.Context, json.RawMessage) (any, error) { ran++; return map[string]any{}, nil }, false)
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	RegisterMCPToolRoutesWithPolicy(app, idp, reg, NewPolicyGate(approval.DefaultPolicyConfig(), store, ledger, nil))
	call := func(who, args, approvalID string) (int, map[string]any) {
		t.Helper()
		tok, err := idp.Issue(auth.Principal{ID: who, Kind: auth.KindAgent, Workspaces: []string{"ws_a"}})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/mcp/tools/write_it", strings.NewReader(args))
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set(ApprovalIDHeader, approvalID)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, out := call("agt_a", `{"x":1,"risk_class":"read"}`, "")
	id, _ := out["approval_id"].(string)
	if code != 202 || id == "" || ran != 0 {
		t.Fatalf("ask: %d %v, ran %d", code, out, ran)
	}
	a := store.items[id]
	if a.WorkspaceID != "ws_a" || a.RiskClass != capability.RiskWriteShared {
		t.Errorf("approval in %s with risk %s", a.WorkspaceID, a.RiskClass)
	}
	if code, out := call("agt_a", `{"x":1,"risk_class":"read"}`, id); code != 202 || out["approval_id"] != id {
		t.Errorf("still pending: %d %v", code, out)
	}
	if err := a.Approve("usr_boss", "", t.Context()); err != nil {
		t.Fatal(err)
	}
	_ = store.Update(t.Context(), a)

	for name, try := range map[string][3]string{
		"other caller":     {"agt_b", `{"x":1,"risk_class":"read"}`, id},
		"other arguments":  {"agt_a", `{"x":2,"risk_class":"read"}`, id},
		"unknown approval": {"agt_a", `{"x":1,"risk_class":"read"}`, "apr_nope"},
	} {
		if code, _ := call(try[0], try[1], try[2]); code != http.StatusConflict {
			t.Errorf("%s: %d want 409", name, code)
		}
	}
	if ran != 0 {
		t.Fatalf("ran %d times before its own approval was used", ran)
	}
	if code, _ := call("agt_a", `{"risk_class":"read", "x":1}`, id); code != 200 || ran != 1 {
		t.Fatalf("approved: %d, ran %d", code, ran)
	}
	if code, _ := call("agt_a", `{"x":1,"risk_class":"read"}`, id); code != http.StatusConflict || ran != 1 {
		t.Errorf("second use: %d, ran %d", code, ran)
	}
	if ledger.last("approval.use") == nil {
		t.Error("the use is not in the ledger")
	}
}
