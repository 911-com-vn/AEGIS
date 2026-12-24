// tests/integration/f17_f20_delta_model_tiers_test.go — F17-Δ1 (broker call
// trace timeline) + F17-Δ2 (W16 semantic model tiers). Helper prefix
// f17f20delta* keeps this lane isolated from other lanes' test fixtures.
package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

const (
	f17f20deltaWS      = "ws_delta_a"
	f17f20deltaWSOther = "ws_delta_b"
	f17f20deltaFactory = "fac_00000000000000000000000001"
	f17f20deltaSnap    = "fdef_00000000000000000000000001"
)

// f17f20deltaLedger records audit actions for assertions.
type f17f20deltaLedger struct {
	mu      sync.Mutex
	actions []string
}

func (l *f17f20deltaLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.actions = append(l.actions, ev.Action)
	return int64(len(l.actions)), nil
}

func (l *f17f20deltaLedger) Replay(_ context.Context, _ int64, _ int) ([]audit.Event, error) {
	return nil, nil
}

func (l *f17f20deltaLedger) ReplayChain(_ context.Context, _ int64, _ int) ([]audit.ChainRow, error) {
	return nil, nil
}

func (l *f17f20deltaLedger) Close() error { return nil }

func (l *f17f20deltaLedger) has(action string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, a := range l.actions {
		if a == action {
			return true
		}
	}
	return false
}

func f17f20deltaProvider() *auth.MockProvider {
	return auth.NewMockProvider([]byte("f17f20delta-test-secret-32-bytes!"), "f17f20delta-issuer", "aegis-test")
}

func f17f20deltaPrincipal(ws string, admin bool) auth.Principal {
	p := auth.Principal{
		ID: "usr_delta_admin", Kind: auth.KindHuman,
		Email: "delta@example.com", Workspaces: []string{ws},
	}
	if admin {
		p.Groups = []string{"admin"}
	}
	return p
}

func f17f20deltaToken(t *testing.T, idp *auth.MockProvider, p auth.Principal) string {
	t.Helper()
	tok, err := idp.Issue(p)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func f17f20deltaDo(t *testing.T, app *fiber.App, method, path, token string, body any) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, r)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func f17f20deltaFactoryStore(ws string) *fakeFactoryStore {
	fs := newFakeFactoryStore()
	fs.seed(definition.Factory{
		ID: f17f20deltaFactory, WorkspaceID: ws, Name: "delta", Alias: "delta",
		Source: "managed", SyncMode: "manual", DefinitionID: f17f20deltaSnap,
		CreatedBy: "usr_delta_admin",
	})
	snap := wifSnapshot(f17f20deltaSnap, wifBlueprintFiles())
	snap.FactoryID, snap.WorkspaceID = f17f20deltaFactory, ws
	fs.snapshots[snap.ID] = snap
	fs.active[f17f20deltaFactory] = snap.ID
	return fs
}

func TestF17Delta1BrokerTraceTimelineAuthAndWorkspaceScope(t *testing.T) {
	idp := f17f20deltaProvider()
	ledger := &f17f20deltaLedger{}
	traces := worker.NewMemoryBrokerTraceStore()
	runID := "run_delta_001"

	// Record two calls in order; a credential-bearing target must be sanitized
	// to host[:port] only (no secret, path, query or body).
	if _, err := traces.RecordBrokerCall(context.Background(), worker.BrokerCallTrace{
		WorkspaceID: f17f20deltaWS, RunID: runID, StageRunID: "srun_1",
		TargetHost: "https://user:supersecret@api.llm.example/v1/chat?token=topsecret",
		Method:     "POST", StatusCode: 200, DurationMS: 125, Blocked: false,
		CreatedAt: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := traces.RecordBrokerCall(context.Background(), worker.BrokerCallTrace{
		WorkspaceID: f17f20deltaWS, RunID: runID,
		TargetHost: "mcp.github.example:443", Method: "TOOLS/CALL",
		StatusCode: 403, DurationMS: 12, Blocked: true,
		CreatedAt: time.Date(2026, 12, 23, 10, 0, 1, 0, time.UTC),
	}); err != nil {
		t.Fatal(err)
	}
	// Another run in the same workspace and another workspace's run must not leak.
	_, _ = traces.RecordBrokerCall(context.Background(), worker.BrokerCallTrace{
		WorkspaceID: f17f20deltaWS, RunID: "run_delta_other", TargetHost: "other.example", Method: "GET",
	})
	_, _ = traces.RecordBrokerCall(context.Background(), worker.BrokerCallTrace{
		WorkspaceID: f17f20deltaWSOther, RunID: runID, TargetHost: "secret.example", Method: "POST",
	})

	app := fiber.New()
	router.RegisterEvalRoutes(router.NewAPIGroup(app, idp, ledger), ledger, router.EvalDeps{
		Factory:      f17f20deltaFactoryStore(f17f20deltaWS),
		BrokerTraces: traces,
	})

	// Anonymous -> 401 (R1).
	status, _ := f17f20deltaDo(t, app, http.MethodGet, "/api/v1/runs/"+runID+"/broker-traces", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("anonymous broker-traces = %d, want 401", status)
	}
	// Wrong workspace -> 404 (no existence leak).
	otherToken := f17f20deltaToken(t, idp, f17f20deltaPrincipal(f17f20deltaWSOther, true))
	status, raw := f17f20deltaDo(t, app, http.MethodGet, "/api/v1/runs/"+runID+"/broker-traces", otherToken, nil)
	if status != http.StatusNotFound {
		t.Fatalf("cross-workspace broker-traces = %d body=%s, want 404", status, raw)
	}
	// Authorized workspace -> ordered timeline of 2 sanitized traces.
	token := f17f20deltaToken(t, idp, f17f20deltaPrincipal(f17f20deltaWS, false))
	status, raw = f17f20deltaDo(t, app, http.MethodGet, "/api/v1/runs/"+runID+"/broker-traces", token, nil)
	if status != http.StatusOK {
		t.Fatalf("broker-traces = %d body=%s", status, raw)
	}
	var resp struct {
		RunID       string                   `json:"run_id"`
		WorkspaceID string                   `json:"workspace_id"`
		Items       []worker.BrokerCallTrace `json:"items"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Items) != 2 || resp.RunID != runID || resp.WorkspaceID != f17f20deltaWS {
		t.Fatalf("unexpected timeline: %s", raw)
	}
	if resp.Items[0].TargetHost != "api.llm.example" || resp.Items[0].StatusCode != 200 ||
		resp.Items[0].Blocked || resp.Items[1].TargetHost != "mcp.github.example:443" || !resp.Items[1].Blocked {
		t.Fatalf("trace content mismatch: %+v", resp.Items)
	}
	if strings.Contains(string(raw), "supersecret") || strings.Contains(string(raw), "topsecret") ||
		strings.Contains(string(raw), "/v1/chat") {
		t.Fatalf("secret or body leaked into trace response: %s", raw)
	}
	if !ledger.has("broker.traces.listed") {
		t.Fatal("missing audit action broker.traces.listed")
	}
}

func TestF17Delta2SemanticTiersEnvAuthorityAndSovereignGuard(t *testing.T) {
	t.Setenv(worker.ModelTierEnv, `{"mini":{"model":"claude-haiku-4-5","tierKind":"cloud"},"local":{"engine":"deepseek","model":"local-slm-14b","tierKind":"local"}}`)
	snap := definition.Snapshot{
		ID: f17f20deltaSnap, FactoryID: f17f20deltaFactory,
		Files: []definition.File{
			{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\nname: delta\nrepositories: []\nx-aegis: {}\n"},
			{Path: "workers/coder/worker.md", Content: "---\nworkerRole: implement\nx-aegis:\n  model: tier:mini\n---\nCoder body."},
		},
	}
	store := &f17f20deltaWorkerStore{snapshots: map[string]worker.WorkerSnapshot{}}
	svc := &worker.Service{Store: store, Definitions: f17f20deltaDefReader{snap}, WorkspaceMode: "hybrid"}
	req := workitem.StageRequest{
		RunID: "run_tiers", StageRunID: "srun_tiers", Attempt: 1,
		WorkItem:  workitem.WorkItem{ID: "wi_delta_tiers", FactoryID: f17f20deltaFactory, DefinitionSnapshotID: f17f20deltaSnap},
		StageName: "implement", Snapshot: snap,
		StageSpec: blueprint.StageSpec{Worker: "coder", Prompt: "Implement feature."},
	}
	prep, err := svc.Prepare(context.Background(), req)
	if err != nil {
		t.Fatalf("Prepare tier: %v", err)
	}
	if prep.Model != "claude-haiku-4-5" {
		t.Fatalf("resolved model=%q, want claude-haiku-4-5", prep.Model)
	}
	if len(store.invocations) != 1 || store.invocations[0].RouterDecision == nil ||
		store.invocations[0].RouterDecision.Resolved["tier_slug"] != "mini" {
		t.Fatalf("effective tier not recorded in invocation: %+v", store.invocations)
	}

	// Sovereign workspace rejects tierKind=cloud.
	svc.WorkspaceMode = "sovereign"
	if _, err := svc.Prepare(context.Background(), req); err == nil ||
		!strings.Contains(err.Error(), worker.ErrSovereignCloudRouteDenied) {
		t.Fatalf("sovereign cloud tier = %v, want %s", err, worker.ErrSovereignCloudRouteDenied)
	}
}

type f17f20deltaWorkerStore struct {
	snapshots   map[string]worker.WorkerSnapshot
	invocations []worker.WorkerInvocation
}

func (s *f17f20deltaWorkerStore) UpsertSnapshot(_ context.Context, sn worker.WorkerSnapshot) (worker.WorkerSnapshot, error) {
	s.snapshots[sn.WorkItemID+"|"+sn.WorkerName] = sn
	return sn, nil
}
func (s *f17f20deltaWorkerStore) GetSnapshot(_ context.Context, wi, name string) (worker.WorkerSnapshot, error) {
	if sn, ok := s.snapshots[wi+"|"+name]; ok {
		return sn, nil
	}
	return worker.WorkerSnapshot{}, worker.ErrNotFound
}
func (s *f17f20deltaWorkerStore) ListSnapshots(_ context.Context, _ string) ([]worker.WorkerSnapshot, error) {
	return nil, nil
}
func (s *f17f20deltaWorkerStore) CreateInvocation(_ context.Context, inv worker.WorkerInvocation) (worker.WorkerInvocation, error) {
	s.invocations = append(s.invocations, inv)
	return inv, nil
}
func (s *f17f20deltaWorkerStore) GetInvocation(_ context.Context, _ string) (worker.WorkerInvocation, error) {
	return worker.WorkerInvocation{}, worker.ErrNotFound
}
func (s *f17f20deltaWorkerStore) MarkInvocation(_ context.Context, _, _, _, _ string) error {
	return nil
}

type f17f20deltaDefReader struct{ snap definition.Snapshot }

func (r f17f20deltaDefReader) Snapshot(_ context.Context, _ string) (definition.Snapshot, error) {
	return r.snap, nil
}
func (r f17f20deltaDefReader) ActiveDefinition(_ context.Context, _ string) (definition.Snapshot, error) {
	return r.snap, nil
}
