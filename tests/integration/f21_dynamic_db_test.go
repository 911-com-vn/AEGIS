// tests/integration/f21_dynamic_db_test.go — F21-D1/D5/D8/D9 dynamic DB,
// db_change outbox, deterministic fields, AI autofill and safety backups/clone.
package integration

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/workspace/backups"
	"github.com/aegis/aegis/internal/workspace/data"
	"github.com/aegis/aegis/internal/workspace/webhooks"
)

const f21HookSecret = "whsec_f21DynamicDBSecret123"

type f21AIFunc func(context.Context, data.AITask) (any, error)

func (f f21AIFunc) Run(ctx context.Context, t data.AITask) (any, error) { return f(ctx, t) }

type f21OutboxWebhookSink struct {
	svc     *webhooks.Service
	mu      sync.Mutex
	results []webhooks.DeliveryResult
}

func (s *f21OutboxWebhookSink) OnDBChange(ctx context.Context, ev data.ChangeEvent) error {
	res := s.svc.Deliver(ctx, webhooks.Event{
		WorkspaceID: ev.WorkspaceID, Type: ev.EventType,
		DeliveryID: "dlv_" + ev.RecordID + "_" + ev.Op,
		Payload: map[string]any{
			"workspace_id": ev.WorkspaceID, "table": ev.TableSlug,
			"record_id": ev.RecordID, "op": ev.Op, "new": ev.NewData,
		},
	})
	s.mu.Lock()
	s.results = append(s.results, res...)
	s.mu.Unlock()
	return nil
}

type f21Automations struct {
	src    []backups.AutomationRecord
	cloned []backups.AutomationRecord
}

func (a *f21Automations) ListByWorkspace(_ context.Context, _ string) ([]backups.AutomationRecord, error) {
	return a.src, nil
}

func (a *f21Automations) CloneRecords(_ context.Context, rows []backups.AutomationRecord) error {
	a.cloned = append(a.cloned, rows...)
	return nil
}

type f21HookCapture struct {
	mu      sync.Mutex
	headers []http.Header
	bodies  []string
}

func (c *f21HookCapture) verify(t *testing.T) int {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	v, err := integration.NewVerifier(integration.SchemeAegisV1, []byte(f21HookSecret))
	if err != nil {
		t.Fatal(err)
	}
	for i, h := range c.headers {
		if err := v.Verify(h, []byte(c.bodies[i]), nil); err != nil {
			t.Fatalf("webhook HMAC invalid on delivery %d: %v", i, err)
		}
	}
	return len(c.headers)
}

type f21RedirectDoer struct {
	target string
	client *http.Client
}

func (d f21RedirectDoer) Do(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	u, err := url.Parse(strings.Replace(req.URL.String(), "https://hooks.f21.example/aegis", d.target, 1))
	if err != nil {
		return nil, err
	}
	clone.URL = u
	clone.Host = u.Host
	return d.client.Do(clone)
}

type f21StaticSecret string

func (s f21StaticSecret) Lookup(_ context.Context, _ string) ([]byte, error) { return []byte(s), nil }

type f21Fixture struct {
	ctx     context.Context
	p       auth.Principal
	dataSvc *data.Service
	store   *data.MemoryStore
	bud     budget.TaskBudget
	disp    *data.Dispatcher
	backup  *backups.Service
	autos   *f21Automations
	sink    *f21OutboxWebhookSink
	capture *f21HookCapture
	close   func()
}

func f21NewDynamicDBFixture(t *testing.T) *f21Fixture {
	t.Helper()
	ctx := context.Background()
	p := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_f21_db", "ws_f21_clone"}}
	store := data.NewMemoryStore()
	dataSvc := &data.Service{Store: store}
	bud := budget.NewInMemoryTaskBudget()

	capture := &f21HookCapture{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		capture.mu.Lock()
		capture.headers = append(capture.headers, r.Header.Clone())
		capture.bodies = append(capture.bodies, string(b))
		capture.mu.Unlock()
		w.WriteHeader(200)
	}))
	guard := &webhooks.Guard{Resolve: func(_ context.Context, _ string) ([]net.IP, error) {
		return []net.IP{net.ParseIP("93.184.216.34")}, nil
	}}
	whSvc := &webhooks.Service{
		Store: webhooks.NewMemoryStore(), Guard: guard,
		Secrets: f21StaticSecret(f21HookSecret),
		Doer:    f21RedirectDoer{target: srv.URL, client: srv.Client()},
	}
	if _, err := whSvc.Register(ctx, p, webhooks.RegisterInput{
		WorkspaceID: "ws_f21_db", TargetURL: "https://hooks.f21.example/aegis",
		EventTypes: []string{"db.record.insert", "db.record.update"},
		SecretRef: "env:AEGIS_F21_HOOK", CreatedBy: p.ID,
	}); err != nil {
		t.Fatal(err)
	}
	sink := &f21OutboxWebhookSink{svc: whSvc}
	ai := f21AIFunc(func(_ context.Context, task data.AITask) (any, error) {
		return "ai:" + task.FieldName, nil
	})
	disp := &data.Dispatcher{Store: store, Service: dataSvc, AI: ai, Budget: bud, Sinks: []data.ChangeSink{sink}}
	autos := &f21Automations{src: []backups.AutomationRecord{{ID: "aut_f21", WorkspaceID: "ws_f21_db", Name: "notify", Enabled: true}}}
	backupSvc := &backups.Service{
		Data: store, Snapshots: backups.NewMemorySnapshotStore(),
		Blobs: backups.NewMemoryBlobStore(), Automations: autos,
	}
	return &f21Fixture{
		ctx: ctx, p: p, dataSvc: dataSvc, store: store, bud: bud,
		disp: disp, backup: backupSvc, autos: autos, sink: sink,
		capture: capture, close: srv.Close,
	}
}

// F21-D1/D5/D8: deterministic fields, outbox db_change with signed webhook,
// CSV import, ai_autofill defaults/test-sample/auto_run/skip_ai_fields.
func TestF21DynamicDBAndOutboxDispatcher(t *testing.T) {
	f := f21NewDynamicDBFixture(t)
	defer f.close()
	ctx, p, svc, store := f.ctx, f.p, f.dataSvc, f.store

	tbl, err := svc.CreateTable(ctx, p, "ws_f21_db", "orders", "Orders", nil)
	if err != nil {
		t.Fatal(err)
	}
	fields := []data.Field{
		{Name: "amount", FieldType: "number", Required: true},
		{Name: "qty", FieldType: "number"},
		{Name: "total", FieldType: "formula", Config: map[string]any{"expr": "amount * qty"}},
		{Name: "code", FieldType: "auto_id", Config: map[string]any{"prefix": "ORD-", "width": 5}},
		{Name: "owner", FieldType: "user", Config: map[string]any{"source": "created_by"}},
		{Name: "ai_note", FieldType: "ai_autofill", Config: map[string]any{"trigger_fields": []any{"amount"}}},
	}
	for _, field := range fields {
		if _, err := svc.CreateField(ctx, p, "ws_f21_db", "orders", field); err != nil {
			t.Fatal(err)
		}
	}
	allFields, _ := store.ListFields(ctx, tbl.ID)
	var aiField data.Field
	for _, field := range allFields {
		if field.FieldType == "ai_autofill" {
			aiField = field
		}
	}
	if data.AIFieldModel(aiField) != "tier:mini" || data.AIFieldAutoRun(aiField) {
		t.Fatalf("ai_autofill defaults violated: %+v", aiField)
	}
	rec, err := svc.CreateRecord(ctx, p, "ws_f21_db", "orders", map[string]any{"amount": float64(10), "qty": float64(3)})
	if err != nil {
		t.Fatal(err)
	}
	if rec.Data["total"] != float64(30) || rec.Data["code"] != "ORD-00001" || rec.Data["owner"] != "usr_alice" {
		t.Fatalf("deterministic fields wrong: %+v", rec.Data)
	}
	pending, _ := store.PendingOutbox(ctx, 10)
	if len(pending) != 1 || pending[0].RecordID != rec.ID || pending[0].Op != "insert" {
		t.Fatalf("record + outbox not committed atomically: %+v", pending)
	}

	rep, err := f.disp.DispatchPending(ctx)
	if err != nil || rep.Processed != 1 || rep.SinkErrors != 0 || len(f.sink.results) != 1 || !f.sink.results[0].OK {
		t.Fatalf("dispatch: %+v err=%v webhook=%+v", rep, err, f.sink.results)
	}
	if got := f.capture.verify(t); got != 1 {
		t.Fatalf("expected 1 HMAC-verified webhook delivery, got %d", got)
	}

	n, err := svc.ImportCSV(ctx, p, "ws_f21_db", "orders", strings.NewReader("amount,qty\n5,2\n7,4\n"))
	if err != nil || n != 2 {
		t.Fatalf("csv import: n=%d err=%v", n, err)
	}

	recs, _ := svc.ListRecords(ctx, p, "ws_f21_db", "orders")
	ids := []string{}
	for _, r := range recs {
		ids = append(ids, r.ID)
		f.bud.SetLimit("tsk_ws:ws_f21_db:"+r.ID, 10)
	}
	if _, err := svc.SetAIFieldAutoRun(ctx, p, "ws_f21_db", "orders", aiField.ID, true); err != data.ErrInvalidInput {
		t.Fatalf("auto_run without test-sample must fail: %v", err)
	}
	samples, err := svc.TestSample(ctx, p, "ws_f21_db", "orders", aiField.ID, ids[:3], f.disp.AI, f.bud)
	if err != nil || len(samples) != 3 {
		t.Fatalf("test-sample: %+v err=%v", samples, err)
	}
	if _, err := svc.SetAIFieldAutoRun(ctx, p, "ws_f21_db", "orders", aiField.ID, true); err != nil {
		t.Fatal(err)
	}
	// Create a fresh outbox row for the first record so all 3 sampled records
	// flow through the async AI autofill dispatcher.
	if _, err := svc.UpdateRecord(ctx, p, "ws_f21_db", "orders", rec.ID, map[string]any{"amount": float64(10)}, false); err != nil {
		t.Fatal(err)
	}
	rep2, err := f.disp.DispatchPending(ctx)
	if err != nil || rep2.AIFilled != 3 || rep2.AIErrors != 0 {
		t.Fatalf("ai dispatch: %+v err=%v", rep2, err)
	}
	aiUpdated, _ := store.GetRecord(ctx, "ws_f21_db", tbl.ID, rec.ID)
	if aiUpdated.Data["ai_note"] == "" {
		t.Fatalf("ai_autofill did not persist: %+v", aiUpdated.Data)
	}
	pending, _ = store.PendingOutbox(ctx, 50)
	for _, row := range pending {
		if !row.SkipAIFields {
			t.Fatalf("AI update outbox row must set skip_ai_fields: %+v", row)
		}
	}
	rep3, err := f.disp.DispatchPending(ctx)
	if err != nil || rep3.AIFilled != 0 {
		t.Fatalf("loop guard failed: %+v err=%v", rep3, err)
	}
}

// F21-D9 / R36: preview restore, pre_restore_safety snapshot, safe clone with
// copy_records/copy_history and unpublished automations.
func TestF21BackupRestoreSafetyAndSafeClone(t *testing.T) {
	f := f21NewDynamicDBFixture(t)
	defer f.close()
	ctx, p, svc := f.ctx, f.p, f.dataSvc

	_, _ = svc.CreateTable(ctx, p, "ws_f21_db", "tasks", "Tasks", nil)
	_, _ = svc.CreateField(ctx, p, "ws_f21_db", "tasks", data.Field{Name: "title", FieldType: "text"})
	_, _ = svc.CreateRecord(ctx, p, "ws_f21_db", "tasks", map[string]any{"title": "one"})
	_, _ = svc.CreateRecord(ctx, p, "ws_f21_db", "tasks", map[string]any{"title": "two"})

	sn, err := f.backup.Snapshot(ctx, "ws_f21_db", "v1", backups.KindManual, p.ID)
	if err != nil || sn.RecordCount != 2 {
		t.Fatalf("snapshot: %+v err=%v", sn, err)
	}
	recs, _ := svc.ListRecords(ctx, p, "ws_f21_db", "tasks")
	if err := svc.DeleteRecord(ctx, p, "ws_f21_db", "tasks", recs[0].ID); err != nil {
		t.Fatal(err)
	}
	prev, err := f.backup.Restore(ctx, "ws_f21_db", sn.ID, true, p.ID)
	if err != nil || !prev.Preview || prev.SafetySnapshotID != "" {
		t.Fatalf("preview: %+v err=%v", prev, err)
	}
	applied, err := f.backup.Restore(ctx, "ws_f21_db", sn.ID, false, p.ID)
	if err != nil || applied.SafetySnapshotID == "" {
		t.Fatalf("restore: %+v err=%v", applied, err)
	}
	safety, err := f.backup.Snapshots.Get(ctx, "ws_f21_db", applied.SafetySnapshotID)
	if err != nil || safety.Kind != backups.KindPreRestoreSafe || safety.RecordCount != 1 {
		t.Fatalf("pre_restore_safety missing: %+v err=%v", safety, err)
	}

	clone, err := f.backup.Clone(ctx, "ws_f21_db", "ws_f21_clone", backups.CloneOptions{CopyRecords: true, CopyHistory: true}, p.ID)
	if err != nil || clone.RecordCount != 2 || clone.AutomationCount != 1 {
		t.Fatalf("clone: %+v err=%v", clone, err)
	}
	if len(f.autos.cloned) != 1 || f.autos.cloned[0].Enabled {
		t.Fatalf("R36: cloned automation must be unpublished: %+v", f.autos.cloned)
	}
	clonedRecs, err := svc.ListRecords(ctx, p, "ws_f21_clone", "tasks")
	if err != nil || len(clonedRecs) != 2 {
		t.Fatalf("cloned records: %d err=%v", len(clonedRecs), err)
	}
}
