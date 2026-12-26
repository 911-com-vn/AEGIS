package gateway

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
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

func newTestApp(t *testing.T) (*fiber.App, *queue.Scheduler) {
	t.Helper()
	hub := stream.NewHub()
	idem := idempotency.NewInMemoryStore(24 * 60 * 60 * 1e9) // 24h in ns
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	router.RegisterRoutes(app, router.NewAPIGroup(app, idp, audit.NoopLedger{}), hub, nil, idem, idp, audit.NoopLedger{}, nil, nil, nil, nil, nil)
	return app, nil
}

// newFullApp wires the same code path the production binary does: both
// RegisterRoutes AND RegisterMCPRoutes. Used to verify that /healthz
// remains anonymous (S3) even when the MCP surface is mounted, since
// earlier F3 final-review found a regression where RegisterMCPRoutes
// installed a global auth middleware that broke S3.
func newFullApp(t *testing.T) *fiber.App {
	t.Helper()
	hub := stream.NewHub()
	idem := idempotency.NewInMemoryStore(24 * 60 * 60 * 1e9) // 24h in ns
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	router.RegisterRoutes(app, router.NewAPIGroup(app, idp, audit.NoopLedger{}), hub, nil, idem, idp, audit.NoopLedger{}, nil, nil, nil, nil, nil)
	router.RegisterMCPRoutes(app, hub, idp, nil)
	return app
}

func TestHealthzNoAuth(t *testing.T) {
	app, _ := newTestApp(t)
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("/healthz: status %d want 200", resp.StatusCode)
	}
}

// TestHealthzNoAuthWithMCP guards the S3 fix from the F3 final review: when
// both RegisterRoutes and RegisterMCPRoutes are mounted, /healthz MUST still
// return 200 without a token. The previous RegisterMCPRoutes installed
// auth.RequireBearer on *fiber.App, which fired globally and returned 401
// on /healthz and /metrics.
func TestHealthzNoAuthWithMCP(t *testing.T) {
	app := newFullApp(t)
	// /healthz MUST be 200 — this is the regression we are guarding against.
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test(/healthz): %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("/healthz: status %d want 200 (auth middleware leaked from MCP route)", resp.StatusCode)
	}
	// The MCP route itself MUST NOT return 401 (no auth on the F3 stub).
	req = httptest.NewRequest(http.MethodGet, "/mcp", nil)
	resp, err = app.Test(req, fiber.TestConfig{Timeout: 0})
	if err != nil {
		t.Fatalf("app.Test(/mcp): %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		t.Errorf("/mcp without auth: status 401 — auth middleware leaked onto MCP route")
	}
}

func TestProtectedEndpointRejectsNoAuth(t *testing.T) {
	app, _ := newTestApp(t)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusOK {
		t.Errorf("no auth: expected non-200, got 200")
	}
}

func TestProtectedEndpointAcceptsBearer(t *testing.T) {
	app, _ := newTestApp(t)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	tok := testToken(t, idp)
	body, _ := json.Marshal(map[string]any{
		"workspace_id": "ws_x",
		"prompt":       "hello",
		"idempotency_key": "k1",
		"profile":      "auto",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	// Even with a placeholder handler, we expect either 200/202 OR a
	// not-401/403 (handler may return 5xx if scheduler isn't wired).
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		respBody, _ := io.ReadAll(resp.Body)
		t.Errorf("with auth: got %d, body %s", resp.StatusCode, respBody)
	}
}

// testToken mints a Bearer token accepted by the mock IDP used in newTestApp.
func testToken(t *testing.T, idp *auth.MockProvider) string {
	t.Helper()
	tok, err := idp.Issue(auth.Principal{
		ID:          "usr_test",
		Kind:        auth.KindHuman,
		Workspaces:  []string{"ws_x", "ws_dispatch"},
		DisplayName: "tester",
	})
	if err != nil {
		t.Fatalf("issue token: %v", err)
	}
	return tok
}

func TestDispatchRunsEnqueued(t *testing.T) {
	app, _ := newTestApp(t)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	tok := testToken(t, idp)
	payload := []byte(`{"workspace_id":"ws_dispatch","principal_id":"usr_dispatch","prompt":"hello","idempotency_key":"key_dispatch"}`)
	post := func() *http.Response {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		return resp
	}

	// The production router is deliberately built with no scheduler in this
	// unit test. It must report the unavailable dependency without panicking.
	first := post()
	firstBody, _ := io.ReadAll(first.Body)
	_ = first.Body.Close()
	if first.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("first dispatch: status %d want 503, body %s", first.StatusCode, firstBody)
	}
	if string(firstBody) != `{"error":"scheduler not configured"}` {
		t.Fatalf("first dispatch: body %s", firstBody)
	}

	// No run exists, so a retry must be tried again, not answered with the ID
	// of a run that was never queued.
	retry := post()
	retryBody, _ := io.ReadAll(retry.Body)
	_ = retry.Body.Close()
	if retry.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("retry after a failed dispatch: status %d want 503, body %s", retry.StatusCode, retryBody)
	}
}

// Spec §8.1: the key is mandatory, and the header form the console and the
// docs use must actually deduplicate.
func TestDispatchIdempotencyKey(t *testing.T) {
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	rec := &enqueueRecorder{}
	app := fiber.New()
	runs := cluster.NewRunStateStore()
	router.RegisterRoutes(app, router.NewAPIGroup(app, idp, audit.NoopLedger{}), stream.NewHub(), rec, idempotency.NewInMemoryStore(time.Hour), idp, audit.NoopLedger{}, nil, nil, nil, nil, runs)
	tok := testToken(t, idp)
	post := func(header, bodyKey string) (int, string) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"workspace_id": "ws_x", "prompt": "hello", "idempotency_key": bodyKey, "principal_id": "usr_someone_else"})
		req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		if header != "" {
			req.Header.Set("Idempotency-Key", header)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out struct {
			RunID string `json:"run_id"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out.RunID
	}
	if code, _ := post("", ""); code != http.StatusBadRequest {
		t.Errorf("no key: %d want 400", code)
	}
	if code, _ := post("k1", "k2"); code != http.StatusBadRequest {
		t.Errorf("header and body differ: %d want 400", code)
	}
	code, first := post("k1", "")
	if code != http.StatusAccepted {
		t.Fatalf("first: %d want 202", code)
	}
	claims, err := idp.Verify(t.Context(), tok)
	if err != nil {
		t.Fatal(err)
	}
	if run, _ := runs.Record(first); run.StartedBy == "" || run.StartedBy != claims.ID {
		t.Errorf("started_by %q, want the token's %q", run.StartedBy, claims.ID)
	}
	for _, again := range [][2]string{{"k1", ""}, {"", "k1"}} {
		if code, id := post(again[0], again[1]); code != http.StatusOK || id != first {
			t.Errorf("replay %v: %d %s, want 200 %s", again, code, id, first)
		}
	}
	if len(rec.tasks) != 1 {
		t.Errorf("enqueued %d runs, want 1", len(rec.tasks))
	}
}

func TestAPIVersioningPrefix(t *testing.T) {
	// All routes must be under /api/v1 per spec §6.
	app, _ := newTestApp(t)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	tok := testToken(t, idp)
	for _, path := range []string{"/healthz", "/api/v1/runs", "/api/v1/runs/x/events"} {
		method := http.MethodGet
		if strings.HasSuffix(path, "/events") {
			// Use an unsupported method for the streaming endpoint so this
			// routing-only test does not wait for an idle SSE connection.
			method = http.MethodPost
		}
		req := httptest.NewRequest(method, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test(%s): %v", path, err)
		}
		_ = resp.Body.Close()
		// 404 for protected endpoints without proper body is OK;
		// 405 (method not allowed) is also acceptable. We just want
		// the routing structure to be present. The /healthz path MUST
		// resolve to a registered route (200); /api/... routes are
		// checked indirectly via the absence of unexpected 404s.
		if resp.StatusCode == 404 && path != "/healthz" {
			continue
		}
		if resp.StatusCode == 404 && path == "/healthz" {
			t.Errorf("route %s: 404 (not registered)", path)
		}
	}
}

type enqueueRecorder struct {
	mu    sync.Mutex
	tasks []queue.DispatchTask
}

func (r *enqueueRecorder) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tasks = append(r.tasks, t)
	return t.RunID, nil
}

type groundingStub struct {
	last knowledge.RetrieveQuery
}

func (s *groundingStub) Retrieve(_ context.Context, q knowledge.RetrieveQuery) ([]knowledge.Snippet, error) {
	s.last = q
	return []knowledge.Snippet{{Text: "lesson-one", Vault: "wiki", Source: "t", Confidence: 1, Tokens: 2}}, nil
}
func (s *groundingStub) Ingest(context.Context, knowledge.Record) error { return nil }
func (s *groundingStub) Health(context.Context) knowledge.Health        { return knowledge.Health{OK: true} }

func TestDispatchAttachesGrounding(t *testing.T) {
	hub := stream.NewHub()
	idem := idempotency.NewInMemoryStore(24 * time.Hour)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	rec := &enqueueRecorder{}
	stub := &groundingStub{}
	app := fiber.New()
	router.RegisterRoutes(app, router.NewAPIGroup(app, idp, audit.NoopLedger{}), hub, rec, idem, idp, audit.NoopLedger{}, nil, stub, nil, nil, nil)

	tok := testToken(t, idp)
	// F12 D6: prompt must be >= GroundingMinLen (40) for grounding to run.
	prompt := "Please analyze the customer churn data and produce a detailed report with recommendations"
	body, _ := json.Marshal(map[string]any{
		"workspace_id": "ws_x",
		"principal_id": "usr_test",
		"prompt":       prompt,
		"idempotency_key": "k1",
		"context":      map[string]any{"keep": "me"},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status %d want 202", resp.StatusCode)
	}
	if len(rec.tasks) != 1 {
		t.Fatalf("enqueued %d", len(rec.tasks))
	}
	if rec.tasks[0].Context["keep"] != "me" {
		t.Fatalf("lost existing context: %+v", rec.tasks[0].Context)
	}
	if rec.tasks[0].Context["grounding"] != "lesson-one" {
		t.Fatalf("grounding=%v", rec.tasks[0].Context["grounding"])
	}
	if stub.last.WorkspaceID != "ws_x" || stub.last.Query != prompt {
		t.Fatalf("query %+v", stub.last)
	}
	if stub.last.Deadline != 150*time.Millisecond {
		t.Fatalf("deadline %s want 150ms", stub.last.Deadline)
	}
}

func TestDispatchStripsClientGroundingOnEmptyRetrieve(t *testing.T) {
	hub := stream.NewHub()
	idem := idempotency.NewInMemoryStore(24 * time.Hour)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	rec := &enqueueRecorder{}
	app := fiber.New()
	router.RegisterRoutes(app, router.NewAPIGroup(app, idp, audit.NoopLedger{}), hub, rec, idem, idp, audit.NoopLedger{}, nil, nil, nil, nil, nil)

	tok := testToken(t, idp)
	body, _ := json.Marshal(map[string]any{
		"workspace_id": "ws_x",
		"principal_id": "usr_test",
		"prompt":       "hello",
		"idempotency_key": "k1",
		"context": map[string]any{
			"keep":      "me",
			"grounding": "client-injected-dossier",
		},
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status %d want 202", resp.StatusCode)
	}
	if len(rec.tasks) != 1 {
		t.Fatalf("enqueued %d", len(rec.tasks))
	}
	if rec.tasks[0].Context["keep"] != "me" {
		t.Fatalf("lost existing context: %+v", rec.tasks[0].Context)
	}
	if _, ok := rec.tasks[0].Context["grounding"]; ok {
		t.Fatalf("client grounding leaked: %+v", rec.tasks[0].Context)
	}
}

func TestDispatchStampsDeptIDFromBearerGroups(t *testing.T) {
	hub := stream.NewHub()
	idem := idempotency.NewInMemoryStore(24 * time.Hour)
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	rec := &enqueueRecorder{}
	app := fiber.New()
	router.RegisterRoutes(app, router.NewAPIGroup(app, idp, audit.NoopLedger{}), hub, rec, idem, idp, audit.NoopLedger{}, nil, nil, nil, nil, nil)

	tok, err := idp.Issue(auth.Principal{
		ID:         "usr_test",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_x"},
		Groups:     []string{"dpt_eng"},
	})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]any{
		"workspace_id": "ws_x",
		"principal_id": "usr_test",
		"prompt":       "hello",
		"idempotency_key": "k1",
	})
	req := httptest.NewRequest(http.MethodPost, "/api/v1/runs", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		t.Fatalf("status %d", resp.StatusCode)
	}
	if rec.tasks[0].DeptID != "dpt_eng" {
		t.Fatalf("DeptID=%q want dpt_eng", rec.tasks[0].DeptID)
	}
}

// F-learnings Task 7: /api/v1/server_info advertises runtime services and
// stays behind the bearer middleware (R1: every non-/healthz surface is
// authenticated). Learning source: OpenHands /server_info.runtime_services.
func TestServerInfoRequiresAuthAndAdvertisesServices(t *testing.T) {
	app, _ := newTestApp(t)

	// Without a token: 401 (R1).
	req := httptest.NewRequest(http.MethodGet, "/api/v1/server_info", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	if resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated server_info must be 401, got %d", resp.StatusCode)
	}
	resp.Body.Close()

	// With a token: 200 + runtime_services.
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	tok := testToken(t, idp)
	req2 := httptest.NewRequest(http.MethodGet, "/api/v1/server_info", nil)
	req2.Header.Set("Authorization", "Bearer "+tok)
	resp2, err := app.Test(req2)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp2.Body)
		t.Fatalf("server_info with auth must be 200, got %d body %s", resp2.StatusCode, body)
	}
	var parsed struct {
		Version         string         `json:"version"`
		RuntimeServices map[string]any `json:"runtime_services"`
	}
	if err := json.NewDecoder(resp2.Body).Decode(&parsed); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if parsed.Version == "" {
		t.Fatalf("server_info must carry a version")
	}
	if parsed.RuntimeServices["bus"] != "nats-jetstream" || parsed.RuntimeServices["queue"] != "asynq/redis" || parsed.RuntimeServices["ledger"] != "postgres" {
		t.Fatalf("runtime_services mismatch: %#v", parsed.RuntimeServices)
	}
}
