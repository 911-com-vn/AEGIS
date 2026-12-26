package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
	"github.com/gorilla/websocket"
)

type staff2SpyEnqueuer struct {
	tasks []queue.DispatchTask
}

func (s *staff2SpyEnqueuer) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	s.tasks = append(s.tasks, t)
	return t.RunID, nil
}

type staff2SpySteerPub struct {
	subjects []string
	payloads [][]byte
}

func (s *staff2SpySteerPub) PublishSteer(_ context.Context, wsID, runID string, payload []byte) error {
	s.subjects = append(s.subjects, SteerSubjectFor(wsID, runID))
	s.payloads = append(s.payloads, payload)
	return nil
}

type staff2MemApprovalStore struct {
	mu    sync.Mutex
	items map[string]capability.Approval
}

func newStaff2MemApprovalStore() *staff2MemApprovalStore {
	return &staff2MemApprovalStore{items: map[string]capability.Approval{}}
}

func (s *staff2MemApprovalStore) Create(_ context.Context, a capability.Approval) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[a.ID] = a
	return nil
}

func (s *staff2MemApprovalStore) Get(_ context.Context, id string) (capability.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.items[id]
	if !ok {
		return capability.Approval{}, fiber.ErrNotFound
	}
	return a, nil
}

func (s *staff2MemApprovalStore) List(_ context.Context, _ capability.ApprovalState, _ string) ([]capability.Approval, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []capability.Approval
	for _, a := range s.items {
		out = append(out, a)
	}
	return out, nil
}

func (s *staff2MemApprovalStore) Update(_ context.Context, a capability.Approval) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[a.ID] = a
	return nil
}

func TestFollowupSteerAndDrainCompletedRun(t *testing.T) {
	fq, err := queue.NewFollowupQueue(filepath.Join(t.TempDir(), "followups.json"))
	if err != nil {
		t.Fatalf("NewFollowupQueue: %v", err)
	}
	runs := cluster.NewRunStateStore()
	runs.SetRecord(cluster.RunRecord{
		RunID:       "run_live_1",
		TaskID:      "tsk_shared_1",
		WorkspaceID: "ws_1",
		Status:      cluster.RunRunning,
		Lane:        "fast",
	})
	enq := &staff2SpyEnqueuer{}
	steerPub := &staff2SpySteerPub{}
	disp := &FollowupDispatcher{
		Followups: fq,
		Runs:      runs,
		Enqueuer:  enq,
		SteerPub:  steerPub,
	}

	prevHook := FollowupSteerHook
	FollowupSteerHook = disp.SteerIfActive
	defer func() { FollowupSteerHook = prevHook }()

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	RegisterSystemWiringRoutes(api, SystemWiringDeps{Followups: fq, Runs: runs})

	tok, _ := idp.Issue(auth.Principal{ID: "usr_1", Workspaces: []string{"ws_1"}})

	// 1. busy_mode=steer against a RUNNING run delivers immediately over NATS.
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs/run_live_1/followups",
		bytes.NewBufferString(`{"text":"focus on tests","busy_mode":"steer"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("steer followup failed: err=%v status=%v", err, resp)
	}
	if len(steerPub.subjects) != 1 || steerPub.subjects[0] != "aegis.v1.ws_1.run.run_live_1.steer" {
		t.Fatalf("expected live steer publish, got %v", steerPub.subjects)
	}

	// 2. busy_mode=queue is drained and dispatched once the run becomes terminal.
	qReq := httptest.NewRequest(http.MethodPost, "/api/v1/runs/run_live_1/followups",
		bytes.NewBufferString(`{"text":"next step","busy_mode":"queue"}`))
	qReq.Header.Set("Authorization", "Bearer "+tok)
	qReq.Header.Set("Content-Type", "application/json")
	qResp, err := app.Test(qReq)
	if err != nil || qResp.StatusCode != http.StatusCreated {
		t.Fatalf("queue followup failed: err=%v status=%v", err, qResp)
	}

	runs.SetRecord(cluster.RunRecord{
		RunID:       "run_live_1",
		TaskID:      "tsk_shared_1",
		WorkspaceID: "ws_1",
		Status:      cluster.RunCompleted,
		Lane:        "fast",
	})
	nextID, ok, err := disp.DrainCompletedRun(context.Background(), "run_live_1")
	if err != nil || !ok || nextID == "" {
		t.Fatalf("DrainCompletedRun failed: nextID=%q ok=%v err=%v", nextID, ok, err)
	}
	if len(enq.tasks) != 1 || enq.tasks[0].TaskID != "tsk_shared_1" || enq.tasks[0].Prompt != "next step" {
		t.Fatalf("unexpected dispatched follow-up task: %+v", enq.tasks)
	}
	if len(fq.List("run_live_1")) != 0 {
		t.Fatalf("expected follow-up queue empty after drain")
	}
}

func TestMCPAccessHookEnforcedOnToolInvoke(t *testing.T) {
	access := NewMCPAccessStore()
	access.Set("usr_blocked", "aegis_list_runs", false)

	prev := MCPAccessCheckHook
	MCPAccessCheckHook = func(_ context.Context, principalID, toolName string) bool {
		if allowed, ok := access.CheckExplicit(principalID, toolName); ok {
			return allowed
		}
		return true
	}
	defer func() { MCPAccessCheckHook = prev }()

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	reg := NewF6MCPRegistry(RunTools{Service: &RunService{Runs: cluster.NewRunStateStore()}})
	RegisterMCPToolRoutes(app, idp, reg)

	blockedTok, _ := idp.Issue(auth.Principal{ID: "usr_blocked", Workspaces: []string{"ws_1"}})
	allowedTok, _ := idp.Issue(auth.Principal{ID: "usr_allowed", Workspaces: []string{"ws_1"}})

	r1 := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_list_runs", bytes.NewBufferString(`{}`))
	r1.Header.Set("Authorization", "Bearer "+blockedTok)
	r1.Header.Set("Content-Type", "application/json")
	resp1, _ := app.Test(r1)
	if resp1.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for denied agent, got %d", resp1.StatusCode)
	}

	r2 := httptest.NewRequest(http.MethodPost, "/mcp/tools/aegis_list_runs", bytes.NewBufferString(`{}`))
	r2.Header.Set("Authorization", "Bearer "+allowedTok)
	r2.Header.Set("Content-Type", "application/json")
	resp2, _ := app.Test(r2)
	if resp2.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for unblocked agent, got %d", resp2.StatusCode)
	}
}

func TestApprovalAutoPolicyHookOnlyAutoApprovesLowRisk(t *testing.T) {
	prevAuto := ApprovalAutoPolicyHook
	prevCard := ApprovalCardHook
	defer func() {
		ApprovalAutoPolicyHook = prevAuto
		ApprovalCardHook = prevCard
	}()

	var cards []string
	ApprovalCardHook = func(_ context.Context, a capability.Approval, state string) {
		cards = append(cards, string(a.RiskClass)+":"+state)
	}
	ApprovalAutoPolicyHook = func(_ context.Context, principalID string, _ capability.RiskClass) bool {
		return principalID == "agt_auto"
	}

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	store := newStaff2MemApprovalStore()
	RegisterApprovalRoutesWithDeps(api, store, nil, nil, nil, nil)

	tok, _ := idp.Issue(auth.Principal{ID: "agt_auto", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}})

	// Low-risk read -> auto-approved and card resolved.
	reqLow := httptest.NewRequest(http.MethodPost, "/api/v1/approvals",
		bytes.NewBufferString(`{"principal_id":"agt_auto","workspace_id":"ws_1","action":"fs.read","risk_class":"read"}`))
	reqLow.Header.Set("Authorization", "Bearer "+tok)
	reqLow.Header.Set("Content-Type", "application/json")
	respLow, _ := app.Test(reqLow)
	var apLow capability.Approval
	_ = json.NewDecoder(respLow.Body).Decode(&apLow)
	if apLow.State != capability.ApprovalApproved {
		t.Fatalf("expected low-risk auto-approve, got %q", apLow.State)
	}

	// Shared write -> MUST remain pending (S4/S7 safety).
	reqHigh := httptest.NewRequest(http.MethodPost, "/api/v1/approvals",
		bytes.NewBufferString(`{"principal_id":"agt_auto","workspace_id":"ws_1","action":"git.push","risk_class":"write.shared"}`))
	reqHigh.Header.Set("Authorization", "Bearer "+tok)
	reqHigh.Header.Set("Content-Type", "application/json")
	respHigh, _ := app.Test(reqHigh)
	var apHigh capability.Approval
	_ = json.NewDecoder(respHigh.Body).Decode(&apHigh)
	if apHigh.State != capability.ApprovalPending {
		t.Fatalf("expected write.shared to stay pending, got %q", apHigh.State)
	}

	if len(cards) != 2 || cards[0] != "read:resolved" || cards[1] != "write.shared:open" {
		t.Fatalf("unexpected card states: %v", cards)
	}
}

func TestDispatchInjectsMCPServersAndAuthEventHookRecords(t *testing.T) {
	mcpReg := NewMCPServerRegistry()
	if err := mcpReg.Upsert(MCPServerSpec{
		Name: "docs", Transport: "http", URL: "https://mcp.local/docs", Enabled: true,
	}); err != nil {
		t.Fatalf("Upsert MCP server: %v", err)
	}
	prevDispatchMCP := DispatchMCPServersHook
	DispatchMCPServersHook = func(engine string) map[string]MCPServerSpec {
		return mcpReg.RenderEngineConfig(engine).MCPServers
	}
	defer func() { DispatchMCPServersHook = prevDispatchMCP }()

	var mu sync.Mutex
	var authEvents []string
	auth.SetAuthEventHook(func(_ context.Context, eventType, principalID, outcome, _ string) {
		mu.Lock()
		authEvents = append(authEvents, eventType+":"+principalID+":"+outcome)
		mu.Unlock()
	})
	defer auth.SetAuthEventHook(nil)

	app := fiber.New()
	enq := &staff2SpyEnqueuer{}
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	api := NewAPIGroup(app, idp, audit.NoopLedger{})
	RegisterRoutes(app, api, nil, enq, nil, idp, audit.NoopLedger{}, nil, nil, nil, nil, cluster.NewRunStateStore())

	// Missing token emits auth.missing_token.
	anonReq := httptest.NewRequest(http.MethodGet, "/api/v1/runs", nil)
	_, _ = app.Test(anonReq)

	tok, _ := idp.Issue(auth.Principal{ID: "usr_dev", Workspaces: []string{"ws_1"}})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs",
		bytes.NewBufferString(`{"workspace_id":"ws_1","principal_id":"usr_dev","prompt":"hi","engine":"claude","idempotency_key":"k1"}`))
	req.Header.Set("Authorization", "Bearer "+tok)
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil || resp.StatusCode != http.StatusAccepted {
		t.Fatalf("dispatch failed: err=%v status=%v", err, resp)
	}
	if len(enq.tasks) != 1 {
		t.Fatalf("expected 1 enqueued task, got %d", len(enq.tasks))
	}
	injected, ok := enq.tasks[0].Context["mcp_servers"].(map[string]MCPServerSpec)
	if !ok || injected["docs"].URL != "https://mcp.local/docs" {
		t.Fatalf("expected injected mcp_servers, got %#v", enq.tasks[0].Context["mcp_servers"])
	}

	mu.Lock()
	defer mu.Unlock()
	if len(authEvents) < 2 || authEvents[0] != "auth.missing_token::denied" || authEvents[1] != "auth.verified:usr_dev:ok" {
		t.Fatalf("unexpected auth events: %v", authEvents)
	}
}

func TestTunnelHooksReceiveIdentityFenceAndMetrics(t *testing.T) {
	var mu sync.Mutex
	var fencedNode string
	var gotMetrics []NodeMetricRecord
	prevHooks := TunnelOpsHooks
	TunnelOpsHooks = &TunnelLifecycleHooks{
		OnIdentity: func(_ context.Context, nodeID string) {
			mu.Lock()
			fencedNode = nodeID
			mu.Unlock()
		},
		OnMetrics: func(_ context.Context, rec NodeMetricRecord) {
			mu.Lock()
			gotMetrics = append(gotMetrics, rec)
			mu.Unlock()
		},
	}
	defer func() { TunnelOpsHooks = prevHooks }()

	app := fiber.New()
	reg := cluster.NewRegistry()
	RegisterTunnelRoute(app, reg, "node-secret", false, nil)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = app.Listener(ln) }()
	defer func() { _ = app.Shutdown() }()

	wsURL := "ws://" + ln.Addr().String() + "/aegis/v1/tunnel"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, http.Header{"Authorization": {"Bearer node-secret"}})
	if err != nil {
		t.Fatalf("dial tunnel: %v", err)
	}
	defer conn.Close()

	_ = conn.WriteJSON(map[string]any{
		"kind":            "identity",
		"node_id":         "node_hook_1",
		"machine_metrics": map[string]any{"cpu_pct": 1.25, "ram_used_pct": 42.5, "disk_free_bytes": 123456},
	})
	_ = conn.WriteJSON(map[string]any{
		"kind":            "heartbeat",
		"ts":              time.Now().UnixMilli(),
		"machine_metrics": map[string]any{"cpu_pct": 1.5, "ram_used_pct": 43.0, "disk_free_bytes": 123000},
	})

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		done := fencedNode == "node_hook_1" && len(gotMetrics) >= 2
		mu.Unlock()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	if fencedNode != "node_hook_1" {
		t.Fatalf("expected OnIdentity fence for node_hook_1, got %q", fencedNode)
	}
	if len(gotMetrics) < 2 || gotMetrics[1].NodeID != "node_hook_1" || gotMetrics[1].RAMUsedPct != 43.0 {
		t.Fatalf("expected 2 metrics records for node_hook_1, got %+v", gotMetrics)
	}
}
