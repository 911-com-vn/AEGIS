// Package router - F19 webhook + factory integration route tests.
// Verifies ingress status matrix, no shadowing of F5 /webhooks/approvals,
// factory-scoped authz, and manual fire.
package router

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

type f19rDeliveryStore struct {
	mu   sync.Mutex
	rows map[string]integration.Delivery
}

func newF19rDeliveryStore() *f19rDeliveryStore {
	return &f19rDeliveryStore{rows: map[string]integration.Delivery{}}
}

func (s *f19rDeliveryStore) InsertIdempotent(_ context.Context, d integration.Delivery) (integration.Delivery, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := d.Source + "\x00" + d.DeliveryID
	for _, r := range s.rows {
		if r.Source+"\x00"+r.DeliveryID == key {
			return r, false, nil
		}
	}
	s.rows[d.ID] = d
	return d, true, nil
}

func (s *f19rDeliveryStore) Get(_ context.Context, id string) (integration.Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok {
		return integration.Delivery{}, integration.ErrDeliveryNotFound
	}
	return r, nil
}

func (s *f19rDeliveryStore) GetByExternalID(_ context.Context, source, deliveryID string) (integration.Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if r.Source == source && r.DeliveryID == deliveryID {
			return r, nil
		}
	}
	return integration.Delivery{}, integration.ErrDeliveryNotFound
}

func (s *f19rDeliveryStore) Update(_ context.Context, id string, p integration.DeliveryPatch) (integration.Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok {
		return integration.Delivery{}, integration.ErrDeliveryNotFound
	}
	if p.ProcessStatus != nil {
		r.ProcessStatus = *p.ProcessStatus
	}
	if p.Processed != nil {
		r.Processed = *p.Processed
	}
	if p.WorkItemIDs != nil {
		r.WorkItemIDs = p.WorkItemIDs
	}
	s.rows[id] = r
	return r, nil
}

func (s *f19rDeliveryStore) List(_ context.Context, factoryID, source, status string, _ time.Time, limit int) ([]integration.Delivery, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []integration.Delivery{}
	for _, r := range s.rows {
		if factoryID != "" && r.FactoryID != factoryID {
			continue
		}
		if source != "" && r.Source != source {
			continue
		}
		if status != "" && r.ProcessStatus != status {
			continue
		}
		out = append(out, r)
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (s *f19rDeliveryStore) Retention(context.Context, time.Time, int) (int64, error) { return 0, nil }

type f19rEnqueuer struct{ ids []string }

func (e *f19rEnqueuer) EnqueueIntegration(_ context.Context, id, _ string) error {
	e.ids = append(e.ids, id)
	return nil
}

type f19rFactoryStore struct {
	factory definition.Factory
	snap    definition.Snapshot
}

func (s *f19rFactoryStore) GetFactory(context.Context, string) (definition.Factory, error) {
	return s.factory, nil
}
func (s *f19rFactoryStore) Snapshot(context.Context, string) (definition.Snapshot, error) {
	return s.snap, nil
}
func (s *f19rFactoryStore) ListFactories(context.Context, []string, string, int) ([]definition.Factory, string, error) {
	return []definition.Factory{s.factory}, "", nil
}
func (s *f19rFactoryStore) ListDefinitions(context.Context, string, string, int, bool) ([]definition.Snapshot, string, error) {
	return []definition.Snapshot{s.snap}, "", nil
}
func (s *f19rFactoryStore) CreateFactory(context.Context, definition.CreateFactoryInput) (definition.Factory, error) {
	return definition.Factory{}, nil
}
func (s *f19rFactoryStore) BeginTx(context.Context) (pgx.Tx, error) { return nil, fmt.Errorf("unused") }
func (s *f19rFactoryStore) CreateDefinition(context.Context, pgx.Tx, definition.Snapshot, string, string) (definition.Snapshot, error) {
	return definition.Snapshot{}, nil
}
func (s *f19rFactoryStore) SetActiveDefinition(context.Context, pgx.Tx, string, string, string) error {
	return nil
}
func (s *f19rFactoryStore) UpdateSyncState(context.Context, string, definition.SyncStateUpdate) error {
	return nil
}

type f19rAutoStore struct{ rows []automation.FactoryAutomation }

func (s *f19rAutoStore) ListByFactory(_ context.Context, factoryID string) ([]automation.FactoryAutomation, error) {
	out := []automation.FactoryAutomation{}
	for _, r := range s.rows {
		if r.FactoryID == factoryID {
			out = append(out, r)
		}
	}
	return out, nil
}
func (s *f19rAutoStore) GetAutomation(_ context.Context, id string) (automation.FactoryAutomation, error) {
	for _, r := range s.rows {
		if r.ID == id {
			return r, nil
		}
	}
	return automation.FactoryAutomation{}, fmt.Errorf("automation_not_found")
}

type f19rCreator struct{ ids []string }

func (c *f19rCreator) Create(_ context.Context, in workitem.CreateInput) (workitem.WorkItem, bool, error) {
	id := fmt.Sprintf("wi_f19r_%d", len(c.ids)+1)
	c.ids = append(c.ids, id)
	return workitem.WorkItem{ID: id, FactoryID: in.FactoryID, State: workitem.StateQueued, Source: in.Source}, false, nil
}

func f19rDo(t *testing.T, app *fiber.App, method, target string, body []byte, headers map[string]string) (int, []byte) {
	t.Helper()
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, r)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func f19rSign(secret []byte, body []byte) string {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func TestF19RouteRegistrationAndStatusMatrix(t *testing.T) {
	t.Setenv("AEGIS_GITHUB_WEBHOOK_SECRET", "f19r-github-secret")
	secret := []byte("f19r-github-secret")
	store := newF19rDeliveryStore()
	enq := &f19rEnqueuer{}
	app := fiber.New()
	// F5 static approvals route first, then F19 param route.
	approval.RegisterWebhookReceiver(app, approval.NewWebhookVerifier([]byte("f19r-approval-secret")), nil, nil, nil)
	RegisterFactoryWebhookRoutes(app, WebhookDeps{
		Store: store, Registry: integration.NewRegistry(nil, nil),
		Secrets: integration.NewSecretResolver("", ""), Enqueuer: enq,
	})

	body := []byte(`{"action":"opened","repository":{"full_name":"acme/demo"}}`)
	base := map[string]string{
		"X-GitHub-Event":    "issues",
		"X-GitHub-Delivery": "dlv-r-1",
	}
	// Missing signature -> 401, no enqueue.
	status, raw := f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/github", body, base)
	if status != 401 || !strings.Contains(string(raw), "missing_signature") || len(enq.ids) != 0 {
		t.Fatalf("missing sig: status=%d body=%s", status, raw)
	}
	// Bad signature -> 401.
	bad := map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": "dlv-r-2", "X-Hub-Signature-256": f19rSign([]byte("wrong"), body)}
	status, raw = f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/github", body, bad)
	if status != 401 {
		t.Fatalf("bad sig: status=%d body=%s", status, raw)
	}
	// Valid signature -> 202; replay -> 200 duplicate.
	good := map[string]string{"X-GitHub-Event": "issues", "X-GitHub-Delivery": "dlv-r-1", "X-Hub-Signature-256": f19rSign(secret, body)}
	status, raw = f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/github", body, good)
	if status != 202 || len(enq.ids) != 1 {
		t.Fatalf("valid sig: status=%d body=%s enq=%d", status, raw, len(enq.ids))
	}
	status, raw = f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/github", body, good)
	if status != 200 || !strings.Contains(string(raw), `"status":"duplicate"`) {
		t.Fatalf("replay: status=%d body=%s", status, raw)
	}
	// Unknown source / oversized body / approvals non-shadowing.
	status, _ = f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/unknown_src", body, nil)
	if status != 404 {
		t.Fatalf("unknown source=%d", status)
	}
	big := bytes.Repeat([]byte("x"), 1<<20+1)
	status, _ = f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/github", big, nil)
	if status != 413 {
		t.Fatalf("oversized=%d", status)
	}
	status, raw = f19rDo(t, app, http.MethodPost, "/api/v1/webhooks/approvals", []byte(`{}`), nil)
	if status == 404 || strings.Contains(string(raw), "unknown_source") {
		t.Fatalf("approvals shadowed: status=%d body=%s", status, raw)
	}
}

func TestF19FactoryIntegrationRoutesAuthAndFire(t *testing.T) {
	fac := definition.Factory{
		ID: "fac_0123456789ABCDEFGHJKMNPQRS", WorkspaceID: "ws_f19r",
		Name: "F19 router fixture", Alias: "f19r", Source: "managed",
		DefinitionID: "fdef_0123456789ABCDEFGHJKMNPQRS",
	}
	snap := definition.Snapshot{
		ID: fac.DefinitionID, FactoryID: fac.ID, WorkspaceID: fac.WorkspaceID,
		SchemaVersion: "0.2.0",
		Files: []definition.File{{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\nname: F19\nintegrations:\n  - type: github\n"}},
	}
	auto := automation.FactoryAutomation{
		ID: "aut_f19r_1", Name: "ready", FactoryID: fac.ID, WorkspaceID: fac.WorkspaceID,
		Enabled: true, TriggerSpec: map[string]any{"provider": "github", "event": "issue_created", "trigger_kind": "event"},
		TargetWorker: "foreman",
	}
	idp := auth.NewMockProvider([]byte("f15-test-secret-key-32-bytes!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	deliveries := newF19rDeliveryStore()
	creator := &f19rCreator{}
	RegisterFactoryIntegrationRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), audit.NoopLedger{}, FactoryIntegrationDeps{
		FactoryStore: &f19rFactoryStore{factory: fac, snap: snap},
		Automations:  &f19rAutoStore{rows: []automation.FactoryAutomation{auto}},
		Deliveries:   deliveries, Registry: integration.NewRegistry(nil, nil),
		Secrets:  integration.NewSecretResolver("", ""),
		Creator:  creator, Admission: integration.NewAdmission(20, time.Second),
	})

	tok, err := idp.Issue(auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{fac.WorkspaceID}, Flags: []string{"admin"}})
	if err != nil {
		t.Fatal(err)
	}
	authH := map[string]string{"Authorization": "Bearer " + tok}
	// Unauthenticated -> 401.
	status, _ := f19rDo(t, app, http.MethodGet, "/api/v1/factories/"+fac.ID+"/automations", nil, nil)
	if status != 401 {
		t.Fatalf("unauthenticated=%d", status)
	}
	status, raw := f19rDo(t, app, http.MethodGet, "/api/v1/factories/"+fac.ID+"/automations", nil, authH)
	if status != 200 || !strings.Contains(string(raw), "aut_f19r_1") {
		t.Fatalf("GET automations: status=%d body=%s", status, raw)
	}
	status, raw = f19rDo(t, app, http.MethodGet, "/api/v1/factories/"+fac.ID+"/integrations", nil, authH)
	if status != 200 || !strings.Contains(string(raw), `"secret_configured":false`) {
		t.Fatalf("GET integrations: status=%d body=%s", status, raw)
	}
	// Manual fire -> 1 work item; replay -> fired:0.
	status, raw = f19rDo(t, app, http.MethodPost, "/api/v1/factories/"+fac.ID+"/automations/"+auto.ID+"/fire",
		[]byte(`{"delivery_key":"f19r-key"}`), authH)
	if status != 200 || !strings.Contains(string(raw), `"fired":1`) || len(creator.ids) != 1 {
		t.Fatalf("fire: status=%d body=%s ids=%v", status, raw, creator.ids)
	}
	status, raw = f19rDo(t, app, http.MethodPost, "/api/v1/factories/"+fac.ID+"/automations/"+auto.ID+"/fire",
		[]byte(`{"delivery_key":"f19r-key"}`), authH)
	if status != 200 || !strings.Contains(string(raw), `"fired":0`) || len(creator.ids) != 1 {
		t.Fatalf("fire replay: status=%d body=%s ids=%v", status, raw, creator.ids)
	}
	// Deliveries ledger excludes payload.
	status, raw = f19rDo(t, app, http.MethodGet, "/api/v1/factories/"+fac.ID+"/integrations/deliveries", nil, authH)
	if status != 200 || strings.Contains(string(raw), `"payload"`) {
		t.Fatalf("deliveries: status=%d body=%s", status, raw)
	}
	_ = json.Valid
}
