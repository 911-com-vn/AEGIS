// tests/integration/f19_delta_automation_dx_test.go — F19-Δ1 (D19.11
// Automation DX) + F19-Δ2 (D19.12 Safe Import/Clone Unpublished).
package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

type f19deltaAutoSource struct {
	mu   sync.Mutex
	rows map[string]automation.FactoryAutomation
}

func newF19DeltaAutoSource() *f19deltaAutoSource {
	return &f19deltaAutoSource{rows: map[string]automation.FactoryAutomation{}}
}

func (s *f19deltaAutoSource) add(r automation.FactoryAutomation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rows[r.ID] = r
}

func (s *f19deltaAutoSource) ListForEvent(_ context.Context, workspaceID, _ string) ([]integration.AutomationRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []integration.AutomationRow{}
	for _, r := range s.rows {
		if r.Enabled && (workspaceID == "" || r.WorkspaceID == workspaceID) {
			out = append(out, integration.AutomationRow{
				AutomationID: r.ID, FactoryID: r.FactoryID, WorkspaceID: r.WorkspaceID,
				Name: r.DisplayName, Enabled: r.Enabled, TriggerKind: r.TriggerSpec["trigger_kind"].(string),
				TriggerSpec: r.TriggerSpec, TargetWorker: r.TargetWorker, TargetStage: r.TargetStage,
				TargetOverrides: r.TargetOverrides, DefinitionSnapshotID: r.DefinitionSnapshotID,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].AutomationID < out[j].AutomationID })
	return out, nil
}

func (s *f19deltaAutoSource) ListByFactory(_ context.Context, factoryID string) ([]automation.FactoryAutomation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []automation.FactoryAutomation{}
	for _, r := range s.rows {
		if r.FactoryID == factoryID {
			out = append(out, r)
		}
	}
	return out, nil
}

func (s *f19deltaAutoSource) GetAutomation(_ context.Context, id string) (automation.FactoryAutomation, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok {
		return automation.FactoryAutomation{}, automation.ErrAutomationNotFound
	}
	return r, nil
}

func (s *f19deltaAutoSource) ListCron(_ context.Context) ([]automation.FactoryAutomation, error) {
	return s.ListByFactory(context.Background(), f17f20deltaFactory)
}

func (s *f19deltaAutoSource) MarkFiredIfAbsent(_ context.Context, id, occurrence string, at time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok || r.LastOccurrence == occurrence {
		return false, nil
	}
	r.LastOccurrence, r.LastFiredAt = occurrence, at.UTC()
	s.rows[id] = r
	return true, nil
}

func (s *f19deltaAutoSource) CreateUnpublished(_ context.Context, rows []automation.FactoryAutomation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range rows {
		r.Enabled = false
		r.LastStatus = automation.LastStatusUnpublished
		s.rows[r.ID] = r
	}
	return nil
}

func (s *f19deltaAutoSource) Publish(_ context.Context, id, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok {
		return automation.ErrAutomationNotFound
	}
	r.Enabled = true
	r.LastStatus = automation.LastStatusPublished
	s.rows[id] = r
	return nil
}

func (s *f19deltaAutoSource) PauseConnection(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok {
		return automation.ErrAutomationNotFound
	}
	r.Enabled = true
	r.PausedConnection = true
	r.LastStatus = automation.LastStatusPausedConnection
	s.rows[id] = r
	return nil
}

type f19deltaEnqueuer struct{ queue []string }

func (e *f19deltaEnqueuer) Enqueue(_ context.Context, id string, _ func() error) error {
	e.queue = append(e.queue, id)
	return nil
}

type f19deltaHarness struct {
	app        *fiber.App
	idp        *auth.MockProvider
	ledger     *f17f20deltaLedger
	deliveries *integration.MemoryDeliveryStore
	autos      *f19deltaAutoSource
	creator    *workitem.Service
	wiStore    *wifStore
	enq        *f19deltaEnqueuer
	proc       *integration.Processor
}

func f19deltaNewHarness(t *testing.T) *f19deltaHarness {
	t.Helper()
	snap := wifSnapshot(f17f20deltaSnap, wifBlueprintFiles())
	snap.FactoryID, snap.WorkspaceID = f17f20deltaFactory, f17f20deltaWS
	store := newWIFStore()
	store.addFactory(definition.Factory{
		ID: f17f20deltaFactory, WorkspaceID: f17f20deltaWS, Name: "delta", Alias: "delta",
		Source: "managed", SyncMode: "manual", DefinitionID: f17f20deltaSnap, CreatedBy: "usr_delta_admin",
	})
	store.addSnapshot(snap)
	svc := workitem.NewService(workitem.Config{
		Store: store, Factory: &wifFactoryReader{store: store},
		Enqueuer: &wifEnqueuer{}, Budget: newWIFBudget(),
		Approvals: newWIFApprovals(), Ledger: &wifLedger{},
		Now: func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
	})
	deliveries := integration.NewMemoryDeliveryStore()
	autos := newF19DeltaAutoSource()
	admission := integration.NewAdmissionFromEnv()
	enq := &f19deltaEnqueuer{}
	proc := &integration.Processor{
		Store: deliveries, Registry: integration.NewRegistry(nil, nil),
		Automations: autos, Creator: svc, Admission: admission,
	}
	idp := f17f20deltaProvider()
	ledger := &f17f20deltaLedger{}
	app := fiber.New()
	router.RegisterFactoryIntegrationRoutes(router.NewAPIGroup(app, idp, ledger), ledger, router.FactoryIntegrationDeps{
		FactoryStore: f17f20deltaFactoryStore(f17f20deltaWS),
		Automations:  autos, Deliveries: deliveries, Registry: integration.NewRegistry(nil, nil),
		Secrets: integration.NewSecretResolver("", ""), Creator: svc,
		Admission: admission, Ledger: ledger,
	})
	return &f19deltaHarness{
		app: app, idp: idp, ledger: ledger, deliveries: deliveries,
		autos: autos, creator: svc, wiStore: store, enq: enq, proc: proc,
	}
}

func (h *f19deltaHarness) seedAuto(id, provider, event string, filter map[string]any) {
	spec := map[string]any{"provider": provider, "event": event, "trigger_kind": integration.TriggerKindFromSpec(provider, event)}
	if filter != nil {
		spec["filter"] = filter
	}
	h.autos.add(automation.FactoryAutomation{
		ID: id, FactoryID: f17f20deltaFactory, WorkspaceID: f17f20deltaWS,
		Enabled: true, TriggerSpec: spec, TargetWorker: "foreman",
		DefinitionSnapshotID: f17f20deltaSnap,
	})
}

func f19deltaFirePath(autoID string) string {
	return "/api/v1/factories/" + f17f20deltaFactory + "/automations/" + autoID + "/fire"
}

func TestF19Delta1FireTestModeSamplePayloadSkipWaitsResumeAndLastDelivery(t *testing.T) {
	h := f19deltaNewHarness(t)
	h.seedAuto("aut_delta_fire", "github", "issue_labeled", nil)
	token := f17f20deltaToken(t, h.idp, f17f20deltaPrincipal(f17f20deltaWS, true))

	// mode=test + sample_payload + skip_waits + resume_from_stage.
	status, raw := f17f20deltaDo(t, h.app, http.MethodPost, f19deltaFirePath("aut_delta_fire"), token, map[string]any{
		"mode": "test", "delivery_key": "k1",
		"sample_payload": map[string]any{"manual_note": "synthetic"},
		"skip_waits":     true, "resume_from_stage": "implement",
	})
	if status != http.StatusOK {
		t.Fatalf("test fire = %d body=%s", status, raw)
	}
	var res struct {
		Fired        int      `json:"fired"`
		WorkItemIDs  []string `json:"work_item_ids"`
		Mode         string   `json:"mode"`
		IsTest       bool     `json:"is_test"`
		ReusedStages []string `json:"reused_stages"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		t.Fatal(err)
	}
	if res.Fired != 1 || res.Mode != "test" || !res.IsTest || len(res.ReusedStages) != 1 || res.ReusedStages[0] != "implement" {
		t.Fatalf("unexpected fire response: %s", raw)
	}
	wi, err := h.creator.Get(context.Background(), res.WorkItemIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	if wi.SourceRef["start_stage"] != "implement" && wi.CurrentStage != "implement" {
		t.Fatalf("resume_from_stage not applied: stage=%q ref=%+v", wi.CurrentStage, wi.SourceRef)
	}
	if !integration.IsTestSourceRef(wi.SourceRef) || wi.SourceRef["skip_waits"] != true || wi.SourceRef["reused"] != true {
		t.Fatalf("test work item flags missing: ref=%+v", wi.SourceRef)
	}
	d, err := h.deliveries.GetByExternalID(context.Background(), "manual", "manual:aut_delta_fire:k1:test")
	if err != nil {
		t.Fatal(err)
	}
	if !d.IsTest || !integration.IsTestDelivery(d) || !strings.Contains(string(d.Payload), "synthetic") {
		t.Fatalf("delivery test flags/payload mismatch: %+v", d)
	}
	if !h.ledger.has("automation.fire.test") {
		t.Fatal("missing audit action automation.fire.test")
	}

	// Replay same test key -> fired:0.
	status, raw = f17f20deltaDo(t, h.app, http.MethodPost, f19deltaFirePath("aut_delta_fire"), token, map[string]any{
		"mode": "test", "delivery_key": "k1",
	})
	if status != http.StatusOK || !strings.Contains(string(raw), `"fired":0`) {
		t.Fatalf("test fire replay = %d %s", status, raw)
	}

	// Seed one real delivery with a distinctive payload, then use_last_delivery.
	_, _, err = h.deliveries.InsertIdempotent(context.Background(), integration.Delivery{
		ID: "dlv_real_1", Source: "github", DeliveryID: "gh-real-1",
		WorkspaceID: f17f20deltaWS, FactoryID: f17f20deltaFactory,
		SignatureOK: true, PayloadSHA256: integration.PayloadSHA256([]byte(`{"from_real":true}`)),
		Payload: json.RawMessage(`{"from_real":true}`), ProcessStatus: integration.StatusDone,
	})
	if err != nil {
		t.Fatal(err)
	}
	status, raw = f17f20deltaDo(t, h.app, http.MethodPost, f19deltaFirePath("aut_delta_fire"), token, map[string]any{
		"mode": "live", "delivery_key": "k2", "use_last_delivery": true,
	})
	if status != http.StatusOK || !strings.Contains(string(raw), `"used_last_delivery":true`) {
		t.Fatalf("use_last_delivery fire = %d %s", status, raw)
	}
	liveDelivery, err := h.deliveries.GetByExternalID(context.Background(), "manual", "manual:aut_delta_fire:k2")
	if err != nil {
		t.Fatal(err)
	}
	if liveDelivery.IsTest || !strings.Contains(string(liveDelivery.Payload), "from_real") {
		t.Fatalf("live delivery mismatch: %+v", liveDelivery)
	}
	if !h.ledger.has("automation.fire") {
		t.Fatal("missing audit action automation.fire")
	}

	// Anonymous -> 401; invalid mode -> 400.
	status, _ = f17f20deltaDo(t, h.app, http.MethodPost, f19deltaFirePath("aut_delta_fire"), "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("anon fire = %d, want 401", status)
	}
	status, _ = f17f20deltaDo(t, h.app, http.MethodPost, f19deltaFirePath("aut_delta_fire"), token, map[string]any{"mode": "bogus"})
	if status != http.StatusBadRequest {
		t.Fatalf("invalid mode = %d, want 400", status)
	}
}

type f19deltaMissingConnections struct{ missing bool }

func (c *f19deltaMissingConnections) ConnectionMissing(_ context.Context, _ integration.AutomationRow) bool {
	return c.missing
}

func TestF19Delta1SkipReasonsPausedConnectionAndDbChange(t *testing.T) {
	h := f19deltaNewHarness(t)
	h.seedAuto("aut_delta_bot", "github", "issue_labeled", nil)
	h.seedAuto("aut_delta_label", "github", "issue_labeled", map[string]any{
		"repos": []any{"acme/demo"}, "labels": map[string]any{"in": []any{"factory-ready"}},
	})
	h.seedAuto("aut_delta_conn", "github", "issue_labeled", map[string]any{
		"repos": []any{"acme/demo"},
	})
	connRow, _ := h.autos.GetAutomation(context.Background(), "aut_delta_conn")
	connRow.TriggerSpec["connection_id"] = "conn_revoked"
	h.autos.add(connRow)

	conns := &f19deltaMissingConnections{missing: true}
	h.proc.Connections = conns
	h.proc.PauseConnection = func(ctx context.Context, id string) error {
		return automation.PauseConnection(ctx, h.autos, id)
	}

	// bot_filtered
	botBody := json.RawMessage(`{"action":"labeled","repository":{"full_name":"acme/demo"},"sender":{"login":"dependabot[bot]","type":"Bot"}}`)
	botDelivery, _, err := h.deliveries.InsertIdempotent(context.Background(), integration.Delivery{
		ID: "dlv_bot", Source: "github", DeliveryID: "gh-bot", SignatureOK: true,
		PayloadSHA256: integration.PayloadSHA256(botBody), Payload: botBody,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err := h.proc.Process(context.Background(), botDelivery.ID)
	if err != nil || out.SkipReason != integration.SkipReasonBotFiltered || out.ProcessStatus != integration.StatusIgnored {
		t.Fatalf("bot_filtered: %+v err=%v", out, err)
	}

	// label_mismatch and connection_missing (two separate deliveries so the
	// connection checker is toggled between them).
	labelBody := json.RawMessage(`{"action":"labeled","repository":{"full_name":"acme/demo"},
		"label":{"name":"bug"},"issue":{"number":7,"labels":[{"name":"bug"}]},
		"sender":{"login":"alice","type":"User"}}`)
	// Isolate the label-mismatch automation so other wildcard automations do
	// not match and create work items.
	conns.missing = false
	for _, id := range []string{"aut_delta_bot", "aut_delta_conn"} {
		r, _ := h.autos.GetAutomation(context.Background(), id)
		r.Enabled = false
		h.autos.add(r)
	}
	labelDelivery, _, err := h.deliveries.InsertIdempotent(context.Background(), integration.Delivery{
		ID: "dlv_label", Source: "github", DeliveryID: "gh-label", SignatureOK: true,
		PayloadSHA256: integration.PayloadSHA256(labelBody), Payload: labelBody,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err = h.proc.Process(context.Background(), labelDelivery.ID)
	if err != nil || out.SkipReason != integration.SkipReasonLabelMismatch || out.ProcessStatus != integration.StatusIgnored {
		t.Fatalf("label_mismatch: %+v err=%v", out, err)
	}

	conns.missing = true
	connAuto, _ := h.autos.GetAutomation(context.Background(), "aut_delta_conn")
	connAuto.Enabled = true
	h.autos.add(connAuto)
	connBody := json.RawMessage(`{"action":"labeled","repository":{"full_name":"acme/demo"},
		"label":{"name":"factory-ready"},"issue":{"number":8,"labels":[{"name":"factory-ready"}]},
		"sender":{"login":"alice","type":"User"}}`)
	connDelivery, _, err := h.deliveries.InsertIdempotent(context.Background(), integration.Delivery{
		ID: "dlv_conn", Source: "github", DeliveryID: "gh-conn", SignatureOK: true,
		PayloadSHA256: integration.PayloadSHA256(connBody), Payload: connBody,
	})
	if err != nil {
		t.Fatal(err)
	}
	out, err = h.proc.Process(context.Background(), connDelivery.ID)
	if err != nil || out.SkipReason != integration.SkipReasonConnectionMissing || out.ProcessStatus != integration.StatusIgnored {
		t.Fatalf("connection_missing: %+v err=%v", out, err)
	}
	row, err := h.autos.GetAutomation(context.Background(), "aut_delta_conn")
	if err != nil {
		t.Fatal(err)
	}
	if !row.Enabled || !row.PausedConnection || row.LastStatus != "paused_connection" {
		t.Fatalf("paused_connection must keep enabled=true: %+v", row)
	}

	// Cron timezone (America/New_York = UTC-5 in December) and db_change kind.
	spec := map[string]any{"schedule": map[string]any{"cron": "0 9 * * *", "timezone": "America/New_York"}}
	due, err := automation.NextDueAt(spec, time.Date(2026, 12, 23, 13, 0, 0, 0, time.UTC))
	if err != nil || due == nil || due.Hour() != 14 || due.Minute() != 0 {
		t.Fatalf("tz cron next due = %v err=%v, want 14:00Z", due, err)
	}
	if automation.CronTimezone(map[string]any{}) != "UTC" {
		t.Fatal("default cron timezone must be UTC")
	}
	if got := integration.TriggerKindFromSpec("db_change", "record_inserted"); got != "db_change" || string(automation.TriggerDBChange) != "db_change" {
		t.Fatalf("db_change trigger kind = %q", got)
	}
	dbEv := integration.Event{Source: "db_change", Provider: "db_change", EventKind: "db_change.record_inserted",
		DeliveryID: "db-1", Data: json.RawMessage(`{"table":"tasks"}`)}
	in, err := integration.CreateInputForEvent(dbEv, integration.AutomationRow{
		AutomationID: "aut_delta_db", FactoryID: f17f20deltaFactory, WorkspaceID: f17f20deltaWS,
		TriggerSpec: map[string]any{"provider": "db_change", "event": "record_inserted"},
	}, "dlv_db_1")
	if err != nil || in.Source != "automation" || in.SourceRef["provider"] != "db_change" {
		t.Fatalf("db_change CreateInput = %+v err=%v", in, err)
	}
}

func TestF19Delta2MaterializeUnpublishedRequiresExplicitPublish(t *testing.T) {
	h := f19deltaNewHarness(t)
	rows, err := automation.MaterializeUnpublished(context.Background(), h.autos, []automation.MaterializeInput{{
		ID: "aut_delta_imported", FactoryID: f17f20deltaFactory, WorkspaceID: f17f20deltaWS,
		Name: "imported", Source: "template",
		TriggerSpec: map[string]any{"provider": "github", "event": "issue_labeled", "trigger_kind": "event"},
	}})
	if err != nil || len(rows) != 1 {
		t.Fatalf("MaterializeUnpublished = %v err=%v", rows, err)
	}
	if rows[0].Enabled || rows[0].LastStatus != automation.LastStatusUnpublished {
		t.Fatalf("imported row must be unpublished: %+v", rows[0])
	}
	adminToken := f17f20deltaToken(t, h.idp, f17f20deltaPrincipal(f17f20deltaWS, true))
	memberToken := f17f20deltaToken(t, h.idp, f17f20deltaPrincipal(f17f20deltaWS, false))

	// Unpublished automation cannot fire (409 disabled).
	status, raw := f17f20deltaDo(t, h.app, http.MethodPost, f19deltaFirePath("aut_delta_imported"), adminToken, map[string]any{"delivery_key": "delta2-unpub-1"})
	if status != http.StatusConflict || !strings.Contains(string(raw), "automation_disabled") {
		t.Fatalf("fire unpublished = %d %s", status, raw)
	}
	// Non-admin cannot publish.
	status, _ = f17f20deltaDo(t, h.app, http.MethodPost,
		"/api/v1/factories/"+f17f20deltaFactory+"/automations/aut_delta_imported/publish", memberToken, nil)
	if status != http.StatusForbidden {
		t.Fatalf("member publish = %d, want 403", status)
	}
	// Explicit admin publish -> enabled and fire succeeds.
	status, raw = f17f20deltaDo(t, h.app, http.MethodPost,
		"/api/v1/factories/"+f17f20deltaFactory+"/automations/aut_delta_imported/publish", adminToken, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"published":true`) {
		t.Fatalf("admin publish = %d %s", status, raw)
	}
	status, raw = f17f20deltaDo(t, h.app, http.MethodPost, f19deltaFirePath("aut_delta_imported"), adminToken, map[string]any{"delivery_key": "delta2-pub-1"})
	if status != http.StatusOK || !strings.Contains(string(raw), `"fired":1`) {
		t.Fatalf("fire after publish = %d %s", status, raw)
	}
	if !h.ledger.has("automation.published") {
		t.Fatal("missing audit action automation.published")
	}
}

var _ audit.Ledger = (*f17f20deltaLedger)(nil)
