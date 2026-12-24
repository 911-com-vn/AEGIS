// tests/integration/f19_webhook_signature_test.go — enforces R26 (D19.1).
//
// F19 webhook ingress verifies HMAC signatures on the RAW body before any JSON
// parse; missing/bad signatures return 401 and persist a rejected delivery with
// payload NULL. No development default secret exists (503 fail-closed). The F5
// /api/v1/webhooks/approvals route must never be shadowed.
//
// Shared f19-prefixed harness types live in this file for the other F19 tests.
package integration

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

const (
	f19SecretGitHub = "f19-github-webhook-secret"
	f19SecretLinear = "f19-linear-webhook-secret"
	f19SecretSlack  = "f19-slack-signing-secret"
)

// ---- shared f19 fakes -----------------------------------------------------

type f19AutomationStore struct {
	mu   sync.Mutex
	rows map[string]automation.FactoryAutomation
}

func newF19AutomationStore() *f19AutomationStore {
	return &f19AutomationStore{rows: map[string]automation.FactoryAutomation{}}
}

func (s *f19AutomationStore) add(r automation.FactoryAutomation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[r.ID] = r
}

func (s *f19AutomationStore) UpsertAutomation(_ context.Context, r automation.FactoryAutomation) error {
	s.add(r)
	return nil
}

func (s *f19AutomationStore) DisableMissing(_ context.Context, factoryID string, keep []automation.AutomationKey) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := map[string]bool{}
	for _, k := range keep {
		want[k.Name+":"+itoaF19(k.TriggerIndex)] = true
	}
	n := 0
	for id, r := range s.rows {
		if r.FactoryID != factoryID || !r.Enabled {
			continue
		}
		if !want[r.Name+":"+itoaF19(r.TriggerIndex)] {
			r.Enabled = false
			s.rows[id] = r
			n++
		}
	}
	return n, nil
}

func (s *f19AutomationStore) ListByFactory(_ context.Context, factoryID string) ([]automation.FactoryAutomation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []automation.FactoryAutomation{}
	for _, r := range s.rows {
		if r.FactoryID == factoryID {
			out = append(out, r)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (s *f19AutomationStore) GetAutomation(_ context.Context, id string) (automation.FactoryAutomation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok {
		return automation.FactoryAutomation{}, errF19AutomationNotFound
	}
	return r, nil
}

func (s *f19AutomationStore) ListForEvent(_ context.Context, workspaceID, _ string) ([]integration.AutomationRow, error) {
	s.mu.Lock()
	rows := make([]automation.FactoryAutomation, 0, len(s.rows))
	for _, r := range s.rows {
		rows = append(rows, r)
	}
	s.mu.Unlock()
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	out := []integration.AutomationRow{}
	for _, r := range rows {
		if r.Enabled && (workspaceID == "" || r.WorkspaceID == workspaceID) {
			out = append(out, integration.AutomationRow{
				AutomationID: r.ID, FactoryID: r.FactoryID, WorkspaceID: r.WorkspaceID,
				Name: r.Name, Enabled: r.Enabled, TriggerKind: r.TriggerSpec["trigger_kind"].(string),
				TriggerSpec: r.TriggerSpec, TargetWorker: r.TargetWorker,
				TargetStage: r.TargetStage, TargetOverrides: r.TargetOverrides,
				DefinitionSnapshotID: r.DefinitionSnapshotID,
			})
		}
	}
	return out, nil
}

var errF19AutomationNotFound = &f19Error{"automation_not_found"}

type f19Error struct{ code string }

func (e *f19Error) Error() string { return e.code }

func itoaF19(n int) string {
	if n == 0 {
		return "0"
	}
	out := ""
	for n > 0 {
		out = string(rune('0'+n%10)) + out
		n /= 10
	}
	return out
}

type f19Enqueuer struct {
	mu    sync.Mutex
	queue []string
}

func (e *f19Enqueuer) EnqueueIntegration(_ context.Context, rowID, _ string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.queue = append(e.queue, rowID)
	return nil
}

type f19CapturedHTTP struct {
	mu       sync.Mutex
	requests []f19HTTPReq
	status   int
	body     string
}

type f19HTTPReq struct {
	Method string
	URL    string
	Body   string
	Header http.Header
}

func (t *f19CapturedHTTP) Do(req *http.Request) (*http.Response, error) {
	var b []byte
	if req.Body != nil {
		b, _ = io.ReadAll(req.Body)
	}
	t.mu.Lock()
	t.requests = append(t.requests, f19HTTPReq{
		Method: req.Method, URL: req.URL.String(), Body: string(b), Header: req.Header.Clone(),
	})
	status := t.status
	if status == 0 {
		status = 201
	}
	body := t.body
	if body == "" {
		body = `{"html_url":"https://github.com/acme/demo/issues/1#issuecomment-9"}`
	}
	t.mu.Unlock()
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}, Request: req}, nil
}

type f19RecordingMerge struct {
	mu     sync.Mutex
	calls  []workitem.MergeNotification
}

func (m *f19RecordingMerge) OnMergeNotification(_ context.Context, n workitem.MergeNotification) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.calls = append(m.calls, n)
	return nil
}

type f19Harness struct {
	app       *fiber.App
	idp       *auth.MockProvider
	deliveries *integration.MemoryDeliveryStore
	replies   *integration.MemoryReplyStore
	autos     *f19AutomationStore
	registry  *integration.Registry
	admission *integration.Admission
	enq       *f19Enqueuer
	processor *integration.Processor
	merge     *f19RecordingMerge
	wiSvc     *workitem.Service
	wiStore   *wifStore
	outbound  *f19CapturedHTTP
	factories *fakeFactoryStore
}

func f19NewHarness(t *testing.T) *f19Harness {
	t.Helper()
	t.Setenv("AEGIS_GITHUB_WEBHOOK_SECRET", f19SecretGitHub)
	t.Setenv("AEGIS_LINEAR_WEBHOOK_SECRET", f19SecretLinear)
	t.Setenv("AEGIS_SLACK_SIGNING_SECRET", f19SecretSlack)
	t.Setenv("AEGIS_GITHUB_TOKEN", "ghp_f19OutboundToken12345678")
	t.Setenv("AEGIS_LINEAR_API_KEY", "lin_api_f19OutboundToken123")
	t.Setenv("AEGIS_SLACK_BOT_TOKEN", "xoxb-f19-outbound-token")
	t.Setenv("AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT", "20")

	files := wifBlueprintFiles()
	files["factory.yaml"] += "\nintegrations:\n  - type: github\n  - type: linear\n"
	snap := wifSnapshot(wifSnapshotID, files)
	store := newWIFStore()
	store.addFactory(definition.Factory{
		ID: wifFactoryID, WorkspaceID: wifWorkspace, Name: "F19 fixture",
		Alias: "f19-fixture", Source: "managed", SyncMode: "manual",
		DefinitionID: wifSnapshotID, CreatedBy: "usr_alice",
	})
	store.addSnapshot(snap)

	svc := workitem.NewService(workitem.Config{
		Store: store, Factory: &wifFactoryReader{store: store},
		Enqueuer: &wifEnqueuer{}, Budget: newWIFBudget(),
		Approvals: newWIFApprovals(), Ledger: &wifLedger{},
		Now: func() time.Time { return time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC) },
	})

	outbound := &f19CapturedHTTP{}
	registry := integration.NewRegistry(&integration.OutboundHTTP{Transport: outbound}, nil)
	deliveries := integration.NewMemoryDeliveryStore()
	replies := integration.NewMemoryReplyStore()
	autos := newF19AutomationStore()
	admission := integration.NewAdmissionFromEnv()
	merger := &f19RecordingMerge{}
	enq := &f19Enqueuer{}
	proc := &integration.Processor{
		Store: deliveries, Registry: registry, Automations: autos,
		Creator: svc, Admission: admission,
		Merge: &integration.MergeHandler{
			WorkItems: &f19WorkItemLookup{svc: svc},
			Notifier:  svc,
		},
	}

	idp := auth.NewMockProvider([]byte("f15-test-secret-key-32-bytes!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	// F5 static route must stay registered before the F19 param route.
	approval.RegisterWebhookReceiver(app, approval.NewWebhookVerifier([]byte("aegis-approval-secret")), nil, nil, nil)
	router.RegisterFactoryWebhookRoutes(app, router.WebhookDeps{
		Store: deliveries, Registry: registry,
		Secrets: integration.NewSecretResolver("", ""),
		Enqueuer: enq, Admission: admission, Ledger: audit.NoopLedger{},
	})
	router.RegisterFactoryIntegrationRoutes(router.NewAPIGroup(app, idp, audit.NoopLedger{}), audit.NoopLedger{}, router.FactoryIntegrationDeps{
		FactoryStore: f19FactoryStoreFor(snap, store),
		Automations:  autos, Deliveries: deliveries, Registry: registry,
		Secrets: integration.NewSecretResolver("", ""),
		Creator: svc, Admission: admission, Ledger: audit.NoopLedger{},
		PublicBaseURL: "https://aegis.example",
	})

	return &f19Harness{
		app: app, idp: idp, deliveries: deliveries, replies: replies, autos: autos,
		registry: registry, admission: admission, enq: enq, processor: proc,
		merge: merger, wiSvc: svc, wiStore: store, outbound: outbound,
		factories: f19FactoryStoreFor(snap, store),
	}
}

type f19WorkItemLookup struct {
	svc *workitem.Service
}

func (l *f19WorkItemLookup) FindByGithubPR(_ context.Context, repo string, number int, prURL string) ([]string, error) {
	items, _, err := l.svc.List(context.Background(), "", "", "github", "", 100)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, wi := range items {
		num, _ := wi.SourceRef["number"].(float64)
		if num == 0 {
			if n, ok := wi.SourceRef["number"].(int); ok {
				num = float64(n)
			}
		}
		if wi.SourceRef["repo"] == repo && num == float64(number) {
			out = append(out, wi.ID)
			continue
		}
		if prURL != "" && wi.Result["pr_url"] == prURL {
			out = append(out, wi.ID)
		}
	}
	return out, nil
}

// f19FactoryStoreFor seeds an F15 fake store from the F19 fixture snapshot.
func f19FactoryStoreFor(snap definition.Snapshot, wi *wifStore) *fakeFactoryStore {
	fs := newFakeFactoryStore()
	fac, _ := (&wifFactoryReader{store: wi}).GetFactory(context.Background(), wifFactoryID)
	fs.seed(fac)
	fs.snapshots[snap.ID] = snap
	return fs
}

func f19Sign(scheme string, secret []byte, body []byte, ts string) string {
	mac := hmac.New(sha256.New, secret)
	switch scheme {
	case integration.SchemeSlack:
		mac.Write([]byte("v0:" + ts + ":" + string(body)))
		return "v0=" + hex.EncodeToString(mac.Sum(nil))
	default:
		mac.Write(body)
		return hex.EncodeToString(mac.Sum(nil))
	}
}

func f19Do(t *testing.T, app *fiber.App, method, target string, body []byte, headers map[string]string) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test %s: %v", target, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func f19GithubHeaders(body []byte, deliveryID string) map[string]string {
	return map[string]string{
		"Content-Type":           "application/json",
		"X-GitHub-Event":         "issues",
		"X-GitHub-Delivery":      deliveryID,
		"X-Hub-Signature-256":    "sha256=" + f19Sign(integration.SchemeGitHub, []byte(f19SecretGitHub), body, ""),
	}
}

func f19WireAutomation(h *f19Harness, id, provider, event string, filter map[string]any) automation.FactoryAutomation {
	spec := map[string]any{"provider": provider, "event": event, "trigger_kind": integration.TriggerKindFromSpec(provider, event)}
	if filter != nil {
		spec["filter"] = filter
	}
	row := automation.FactoryAutomation{
		ID: id, Name: strings.TrimPrefix(id, "aut_"), FactoryID: wifFactoryID,
		WorkspaceID: wifWorkspace, Enabled: true, TriggerSpec: spec,
		TargetWorker: "foreman", DefinitionSnapshotID: wifSnapshotID,
		CreatedAt: time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC),
	}
	h.autos.add(row)
	return row
}

func f19ProcessEnqueued(t *testing.T, h *f19Harness) []integration.Delivery {
	t.Helper()
	out := []integration.Delivery{}
	for _, id := range h.enq.queue {
		d, err := h.processor.Process(context.Background(), id)
		if err != nil {
			t.Fatalf("process %s: %v", id, err)
		}
		out = append(out, d)
	}
	return out
}

// ---- R26 signature tests -------------------------------------------------

func TestF19WebhookSignatureRequiredOnRawBody(t *testing.T) {
	h := f19NewHarness(t)
	body := []byte(`{"action":"opened","repository":{"full_name":"acme/demo"},"issue":{"number":1,"title":"Fix"}}`)
	path := "/api/v1/webhooks/github"

	// Missing signature -> 401 missing_signature + rejected delivery (payload NULL).
	status, raw := f19Do(t, h.app, http.MethodPost, path, body, map[string]string{"X-GitHub-Delivery": "dlv-missing", "X-GitHub-Event": "issues"})
	if status != 401 || !strings.Contains(string(raw), "missing_signature") {
		t.Fatalf("missing signature: status=%d body=%s", status, raw)
	}
	rej, err := h.deliveries.GetByExternalID(context.Background(), "github", "dlv-missing")
	if err != nil || rej.SignatureOK || rej.ProcessStatus != integration.StatusRejected || len(rej.Payload) != 0 {
		t.Fatalf("rejected delivery: %+v err=%v", rej, err)
	}

	// Bad signature on tampered body -> 401 bad_signature, 0 work items.
	headers := f19GithubHeaders(body, "dlv-bad")
	status, raw = f19Do(t, h.app, http.MethodPost, path, append(body, ' '), headers)
	if status != 401 || !strings.Contains(string(raw), "bad_signature") {
		t.Fatalf("bad signature: status=%d body=%s", status, raw)
	}
	if len(h.enq.queue) != 0 {
		t.Fatalf("bad signature enqueued %d deliveries", len(h.enq.queue))
	}

	// Valid signature -> 202 accepted.
	status, raw = f19Do(t, h.app, http.MethodPost, path, body, f19GithubHeaders(body, "dlv-good"))
	if status != 202 || !strings.Contains(string(raw), `"status":"accepted"`) {
		t.Fatalf("valid signature: status=%d body=%s", status, raw)
	}
	if len(h.enq.queue) != 1 {
		t.Fatalf("expected 1 queued delivery, got %d", len(h.enq.queue))
	}

	// >1 MiB -> 413.
	big := bytes.Repeat([]byte("x"), f19MaxWebhookBodyTest()+1)
	status, raw = f19Do(t, h.app, http.MethodPost, path, big, f19GithubHeaders(big, "dlv-big"))
	if status != 413 || !strings.Contains(string(raw), "payload_too_large") {
		t.Fatalf("oversized body: status=%d body=%s", status, raw)
	}

	// Unknown source -> 404.
	status, raw = f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/unknown_src", body, nil)
	if status != 404 || !strings.Contains(string(raw), "unknown_source") {
		t.Fatalf("unknown source: status=%d body=%s", status, raw)
	}
}

func f19MaxWebhookBodyTest() int { return 1 << 20 }

func TestF19ApprovalsRouteNotShadowed(t *testing.T) {
	h := f19NewHarness(t)
	// F5 approvals route is signed with X-AEGIS-Signature: v1=...
	body := []byte(`{"approval_id":"apr_1"}`)
	sig := "v1=" + f19Sign(integration.SchemeAegisV1, []byte("aegis-approval-secret"), body, "")
	status, raw := f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/approvals", body,
		map[string]string{"X-AEGIS-Signature": sig, "Idempotency-Key": "idem-f19-1"})
	// F5 receiver requires its verifier secret; with the test's secret configured
	// it returns 202. Without matching verifier it returns 401 (both prove the
	// F5 static route won, not F19's 404 unknown_source).
	if status == 404 || strings.Contains(string(raw), "unknown_source") {
		t.Fatalf("F19 shadowed F5 approvals route: status=%d body=%s", status, raw)
	}
}

func TestF19SecretUnconfiguredFailClosed(t *testing.T) {
	h := f19NewHarness(t)
	t.Setenv("AEGIS_GITHUB_WEBHOOK_SECRET", "")
	body := []byte(`{"action":"opened"}`)
	status, raw := f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github", body, f19GithubHeaders(body, "dlv-no-secret"))
	if status != 503 || !strings.Contains(string(raw), "secret_unconfigured") {
		t.Fatalf("secret must fail closed: status=%d body=%s", status, raw)
	}
	if len(h.enq.queue) != 0 {
		t.Fatal("unconfigured secret enqueued work")
	}
}

func TestF19SignatureSchemesLinearSlackAndCustom(t *testing.T) {
	h := f19NewHarness(t)
	now := time.Now()
	// Linear: HMAC + webhookTimestamp skew <=60s.
	ts := now.UnixMilli()
	lbody := []byte(`{"type":"Issue","action":"create","webhookId":"lin-1","webhookTimestamp":` + itoa64F19(ts) + `}`)
	lh := map[string]string{
		"Linear-Signature": f19Sign(integration.SchemeLinear, []byte(f19SecretLinear), lbody, ""),
	}
	status, raw := f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/linear", lbody, lh)
	if status != 202 {
		t.Fatalf("linear valid: status=%d body=%s", status, raw)
	}
	old := []byte(`{"type":"Issue","action":"create","webhookId":"lin-old","webhookTimestamp":` + itoa64F19(now.Add(-5*time.Minute).UnixMilli()) + `}`)
	oh := map[string]string{"Linear-Signature": f19Sign(integration.SchemeLinear, []byte(f19SecretLinear), old, "")}
	status, raw = f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/linear", old, oh)
	if status != 401 {
		t.Fatalf("linear skew must be 401: status=%d body=%s", status, raw)
	}

	// Slack v0 + url_verification challenge.
	sts := itoa64F19(now.Unix())
	sbody := []byte(`{"type":"url_verification","challenge":"f19-challenge","event_id":"slk-1"}`)
	sh := map[string]string{
		"X-Slack-Request-Timestamp": sts,
		"X-Slack-Signature":         f19Sign(integration.SchemeSlack, []byte(f19SecretSlack), sbody, sts),
	}
	status, raw = f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/slack", sbody, sh)
	if status != 200 || !strings.Contains(string(raw), "f19-challenge") {
		t.Fatalf("slack challenge: status=%d body=%s", status, raw)
	}

	// Custom webhook: token scheme.
	t.Setenv("AEGIS_SECRET_SENTRY_HOOK", "f19-custom-token")
	h.registry.SetCustom("sentry", integration.CustomWebhookConfig{
		Name: "sentry", AuthMode: "token", SecretName: "SENTRY_HOOK",
		DeliveryIDHeader: "X-AEGIS-Delivery",
	})
	cbody := []byte(`{"action":"opened"}`)
	status, raw = f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/sentry", cbody,
		map[string]string{"Authorization": "Bearer f19-custom-token", "X-AEGIS-Delivery": "cust-1"})
	if status != 202 {
		t.Fatalf("custom token: status=%d body=%s", status, raw)
	}
	status, _ = f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/sentry", cbody,
		map[string]string{"Authorization": "Bearer wrong", "X-AEGIS-Delivery": "cust-2"})
	if status != 401 {
		t.Fatalf("custom bad token must be 401, got %d", status)
	}
}

func itoa64F19(n int64) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	out := ""
	for n > 0 {
		out = string(rune('0'+n%10)) + out
		n /= 10
	}
	if neg {
		return "-" + out
	}
	return out
}

var _ = json.Unmarshal
