package data

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
)

func principal(ws string) auth.Principal {
	return auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{ws}, Groups: []string{"member"}}
}

func newTestService() (*Service, *MemoryStore) {
	st := NewMemoryStore()
	return &Service{Store: st, Now: func() time.Time { return fixedTime() }}, st
}

func fixedTime() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) }

func TestDeterministicFieldComputationZeroTokens(t *testing.T) {
	fields := []Field{
		{ID: "f_price", Name: "price", FieldType: "number"},
		{ID: "f_qty", Name: "qty", FieldType: "number"},
		{ID: "f_total", Name: "total", FieldType: "formula", Config: map[string]any{"expr": "price * qty + 2"}},
		{ID: "f_link", Name: "customer", FieldType: "link"},
		{ID: "f_lookup", Name: "customer_name", FieldType: "lookup", Config: map[string]any{"link_field": "customer", "target_field": "name"}},
		{ID: "f_rollup", Name: "order_sum", FieldType: "rollup", Config: map[string]any{"link_field": "customer", "target_field": "amount", "agg": "sum"}},
		{ID: "f_user", Name: "owner", FieldType: "user", Config: map[string]any{"source": "created_by"}},
		{ID: "f_auto", Name: "code", FieldType: "auto_id", Config: map[string]any{"prefix": "INV-", "width": 6}},
	}
	customer := Record{ID: "wrec_c1", TableID: "wtbl_c", Data: map[string]any{"name": "Acme", "amount": float64(42)}}
	order := Record{ID: "wrec_o1", TableID: "wtbl_o", CreatedBy: "usr_alice",
		Data: map[string]any{"price": float64(10), "qty": float64(3), "customer": "wrec_c1"}}
	got := ComputeDeterministic(fields, order, []Record{customer, order}, func(_, _ string) int64 { return 7 })
	if got["total"] != float64(32) || got["customer_name"] != "Acme" || got["order_sum"] != float64(42) ||
		got["owner"] != "usr_alice" || got["code"] != "INV-000007" {
		t.Fatalf("unexpected deterministic values: %+v", got)
	}
}

func TestRecordCRUDOutboxAndWorkspaceIsolation(t *testing.T) {
	ctx := context.Background()
	svc, st := newTestService()
	p := principal("ws_a")
	other := principal("ws_b")

	tbl, err := svc.CreateTable(ctx, p, "ws_a", "orders", "Orders", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Cross-workspace read returns not_found (404).
	if _, err := svc.GetTable(ctx, other, "ws_a", "orders"); err != ErrNotFound {
		t.Fatalf("cross-workspace table access must be not_found: %v", err)
	}
	aiCfg := NormalizeAIFieldConfig(nil)
	if aiCfg["model"] != "tier:mini" || aiCfg["auto_run"] != false {
		t.Fatalf("bad ai_autofill defaults: %+v", aiCfg)
	}
	if _, err := svc.CreateField(ctx, p, "ws_a", "orders", Field{Name: "ai_note", FieldType: "ai_autofill"}); err != nil {
		t.Fatal(err)
	}
	fields, _ := st.ListFields(ctx, tbl.ID)
	if len(fields) != 1 || AIFieldModel(fields[0]) != "tier:mini" || AIFieldAutoRun(fields[0]) {
		t.Fatalf("ai field defaults not persisted: %+v", fields)
	}
	if _, err := svc.CreateField(ctx, p, "ws_a", "orders", Field{Name: "amount", FieldType: "number", Required: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateRecord(ctx, p, "ws_a", "orders", map[string]any{}); err != ErrInvalidInput {
		t.Fatalf("required field not enforced: %v", err)
	}
	rec, err := svc.CreateRecord(ctx, p, "ws_a", "orders", map[string]any{"amount": float64(10)})
	if err != nil {
		t.Fatal(err)
	}
	pending, _ := st.PendingOutbox(ctx, 10)
	if len(pending) != 1 || pending[0].Op != "insert" || pending[0].RecordID != rec.ID || pending[0].NewData["amount"] != float64(10) {
		t.Fatalf("insert outbox missing: %+v", pending)
	}
	if _, err := svc.UpdateRecord(ctx, other, "ws_a", "orders", rec.ID, map[string]any{"amount": float64(20)}, false); err != ErrNotFound {
		t.Fatalf("cross-workspace update must be not_found: %v", err)
	}
	updated, err := svc.UpdateRecord(ctx, p, "ws_a", "orders", rec.ID, map[string]any{"amount": float64(20)}, false)
	if err != nil || updated.Version != 2 {
		t.Fatalf("update: %+v err=%v", updated, err)
	}
	if err := svc.DeleteRecord(ctx, p, "ws_a", "orders", rec.ID); err != nil {
		t.Fatal(err)
	}
	pending, _ = st.PendingOutbox(ctx, 10)
	if len(pending) != 3 || pending[1].Op != "update" || pending[2].Op != "delete" {
		t.Fatalf("outbox rows = %+v", pending)
	}
}

type stubAI struct {
	calls int
	val   any
	err   error
}

func (a *stubAI) Run(_ context.Context, _ AITask) (any, error) {
	a.calls++
	if a.err != nil {
		return nil, a.err
	}
	return a.val, nil
}

type stubSink struct {
	events []ChangeEvent
	err    error
}

func (s *stubSink) OnDBChange(_ context.Context, ev ChangeEvent) error {
	s.events = append(s.events, ev)
	return s.err
}

func TestAITestSampleCapAndDispatcherLoopGuard(t *testing.T) {
	ctx := context.Background()
	svc, st := newTestService()
	p := principal("ws_a")
	if _, err := svc.CreateTable(ctx, p, "ws_a", "leads", "Leads", nil); err != nil {
		t.Fatal(err)
	}
	f, err := svc.CreateField(ctx, p, "ws_a", "leads", Field{
		Name: "summary", FieldType: "ai_autofill",
		Config: map[string]any{"trigger_fields": []any{"note"}, "ai_prompt": "summarize"},
	})
	if err != nil {
		t.Fatal(err)
	}
	bud := budget.NewInMemoryTaskBudget()
	recs := []string{}
	for i := 0; i < 6; i++ {
		r, err := svc.CreateRecord(ctx, p, "ws_a", "leads", map[string]any{"note": "hello"})
		if err != nil {
			t.Fatal(err)
		}
		recs = append(recs, r.ID)
		bud.SetLimit(aiTaskBudgetID("ws_a", r.ID), 10)
	}
	ai := &stubAI{val: "AI summary"}
	if _, err := svc.TestSample(ctx, p, "ws_a", "leads", f.ID, recs, ai, bud); err != ErrSampleTooMany {
		t.Fatalf("test-sample >5 must be rejected: %v", err)
	}
	res, err := svc.TestSample(ctx, p, "ws_a", "leads", f.ID, recs[:3], ai, bud)
	if err != nil || len(res) != 3 || ai.calls != 3 {
		t.Fatalf("test-sample: %+v err=%v calls=%d", res, err, ai.calls)
	}
	// Enabling auto_run before test sample on a fresh field fails.
	f2, _ := svc.CreateField(ctx, p, "ws_a", "leads", Field{Name: "summary2", FieldType: "ai_autofill"})
	if _, err := svc.SetAIFieldAutoRun(ctx, p, "ws_a", "leads", f2.ID, true); err != ErrInvalidInput {
		t.Fatalf("auto_run without sample must fail: %v", err)
	}
	if _, err := svc.SetAIFieldAutoRun(ctx, p, "ws_a", "leads", f.ID, true); err != nil {
		t.Fatal(err)
	}
	sink := &stubSink{err: errors.New("webhook down")}
	disp := &Dispatcher{Store: st, Service: svc, AI: ai, Budget: bud, Sinks: []ChangeSink{sink}}
	rep, err := disp.DispatchPending(ctx)
	if err != nil || rep.Processed != 6 || rep.AIFilled != 6 || rep.SinkErrors != 6 {
		t.Fatalf("dispatch report=%+v err=%v", rep, err)
	}
	tbl, _ := st.GetTable(ctx, "ws_a", "leads")
	rec, _ := st.GetRecord(ctx, "ws_a", tbl.ID, recs[0])
	if rec.Data["summary"] != "AI summary" || rec.Version != 2 {
		t.Fatalf("AI result not persisted: %+v", rec)
	}
	// Second pass must do nothing: AI update wrote skip_ai_fields=true.
	ai.calls = 0
	rep2, err := disp.DispatchPending(ctx)
	if err != nil || rep2.Processed != 6 || rep2.AIFilled != 0 || ai.calls != 0 {
		t.Fatalf("loop guard failed: rep=%+v ai.calls=%d err=%v", rep2, ai.calls, err)
	}
}

func TestCSVImportLimit(t *testing.T) {
	ctx := context.Background()
	svc, _ := newTestService()
	p := principal("ws_a")
	if _, err := svc.CreateTable(ctx, p, "ws_a", "items", "Items", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateField(ctx, p, "ws_a", "items", Field{Name: "name", FieldType: "text", Required: true}); err != nil {
		t.Fatal(err)
	}
	n, err := svc.ImportCSV(ctx, p, "ws_a", "items", strings.NewReader("name\nalpha\nbeta\n"))
	if err != nil || n != 2 {
		t.Fatalf("import: n=%d err=%v", n, err)
	}
	var big strings.Builder
	big.WriteString("name\n")
	for i := 0; i < MaxCSVRecords+1; i++ {
		big.WriteString("x\n")
	}
	if _, err := svc.ImportCSV(ctx, p, "ws_a", "items", strings.NewReader(big.String())); err != ErrCSVTooLarge {
		t.Fatalf("10k+ rows must be rejected: %v", err)
	}
}
