package security

import (
	"context"
	"testing"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/queue"
)

type recordingEnqueuer struct{ tasks []queue.DispatchTask }

func (e *recordingEnqueuer) Enqueue(_ context.Context, t queue.DispatchTask) (string, error) {
	e.tasks = append(e.tasks, t)
	return t.RunID, nil
}

type recordingLedger struct{ events []audit.Event }

func (l *recordingLedger) Append(_ context.Context, ev audit.Event) (int64, error) {
	l.events = append(l.events, ev)
	return int64(len(l.events)), nil
}

type fakeWorkItems struct {
	factoryID string
	ws        string
	calls     []workitem.CreateInput
	wiID      int
}

func (f *fakeWorkItems) GetFactory(_ context.Context, id string) (definition.Factory, error) {
	if id != f.factoryID {
		return definition.Factory{}, workitem.ErrFactoryNotFound
	}
	return definition.Factory{ID: id, WorkspaceID: f.ws}, nil
}

func (f *fakeWorkItems) Create(_ context.Context, in workitem.CreateInput) (workitem.WorkItem, bool, error) {
	f.calls = append(f.calls, in)
	f.wiID++
	return workitem.WorkItem{ID: "wi_fix_" + string(rune('0'+f.wiID)), FactoryID: in.FactoryID, WorkspaceID: in.WorkspaceID}, false, nil
}

func p(ws string) auth.Principal {
	return auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{ws}}
}

func TestReadonlyScanFindingsFixIgnoreReopenAndAudit(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()
	enq := &recordingEnqueuer{}
	ledger := &recordingLedger{}
	wi := &fakeWorkItems{factoryID: "fac_a", ws: "ws_a"}
	svc := NewService(Config{Store: st, Enqueuer: enq, WorkItems: wi, Ledger: ledger})

	sc, err := svc.StartScan(ctx, p("ws_a"), "ws_a", "fac_a")
	if err != nil || sc.Profile != ProfileReadonly || sc.Status != "queued" || len(enq.tasks) != 1 {
		t.Fatalf("start scan: %+v err=%v enq=%+v", sc, err, enq.tasks)
	}
	if enq.tasks[0].Profile != ProfileReadonly {
		t.Fatalf(" dispatched profile must be readonly: %+v", enq.tasks[0])
	}
	files := map[string]string{
		"src/app.go": "api_key := \"ghp_abcdefghijklmnop123456\"\neval(userInput)\nmd5(s)\n",
	}
	done, err := svc.ExecuteScan(ctx, "ws_a", sc.ID, files)
	if err != nil || done.Status != "completed" || done.Counts["critical"] != 1 || done.Counts["high"] != 1 || done.Counts["low"] != 1 {
		t.Fatalf("execute scan: %+v err=%v", done, err)
	}
	findings, _ := st.ListFindings(ctx, "ws_a", sc.ID, "")
	if len(findings) != 3 || findings[0].Severity != "critical" || findings[0].LineNo != 1 || findings[0].FilePath != "src/app.go" {
		t.Fatalf("findings: %+v", findings)
	}
	crit := findings[0]

	// Ignore requires reason.
	if _, err := svc.Ignore(ctx, p("ws_a"), "ws_a", crit.ID, "  "); err != ErrReasonRequired {
		t.Fatalf("ignore without reason must fail: %v", err)
	}
	fixed, gotWI, err := svc.Fix(ctx, p("ws_a"), "ws_a", crit.ID, "fac_a")
	if err != nil || fixed.Status != "fixing" || fixed.FixWorkItemID == "" || gotWI.ID == "" || len(wi.calls) != 1 {
		t.Fatalf("fix: finding=%+v wi=%+v err=%v calls=%d", fixed, gotWI, err, len(wi.calls))
	}
	if wi.calls[0].SourceRef["finding_id"] != crit.ID {
		t.Fatalf("work item not linked to finding: %+v", wi.calls[0])
	}
	// Cross-workspace actions are not_found.
	if _, _, err := svc.Fix(ctx, p("ws_b"), "ws_b", crit.ID, "fac_a"); err != ErrNotFound {
		t.Fatalf("cross-workspace fix must be not_found: %v", err)
	}

	ignored, err := svc.Ignore(ctx, p("ws_a"), "ws_a", crit.ID, "accepted risk, contact alice@example.com")
	if err != nil || ignored.Status != "ignored" || ignored.IgnoreReason == "" {
		t.Fatalf("ignore: %+v err=%v", ignored, err)
	}
	reopened, err := svc.Reopen(ctx, p("ws_a"), "ws_a", crit.ID)
	if err != nil || reopened.Status != "open" || reopened.IgnoreReason != "" {
		t.Fatalf("reopen: %+v err=%v", reopened, err)
	}
	actions := map[string]bool{}
	for _, ev := range ledger.events {
		actions[ev.Action] = true
	}
	if !actions["security.finding.ignored"] || !actions["security.finding.reopened"] {
		t.Fatalf("missing audit actions: %+v", actions)
	}
	for _, ev := range ledger.events {
		if ev.Action == "security.finding.ignored" && contains(ev.Command, "alice@example.com") {
			t.Fatalf("audit command must be redacted: %q", ev.Command)
		}
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && indexOf(s, sub) >= 0
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
