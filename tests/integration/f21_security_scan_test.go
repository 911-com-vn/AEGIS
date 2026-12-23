// tests/integration/f21_security_scan_test.go — R34: readonly security scan,
// Fix via real workitem.Service.Create, Ignore/Reopen with audit ledger.
package integration

import (
	"context"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/workspace/security"
)

func f21NewWorkItemService() *workitem.Service {
	store := newWIFStore()
	files := wifBlueprintFiles()
	snap := wifSnapshot(wifSnapshotID, files)
	store.addFactory(definition.Factory{
		ID: wifFactoryID, WorkspaceID: wifWorkspace, Name: "F21 fixture",
		Alias: "f21-fixture", Source: "managed", SyncMode: "manual",
		DefinitionID: wifSnapshotID, CreatedBy: "usr_alice",
	})
	store.addSnapshot(snap)
	return workitem.NewService(workitem.Config{
		Store: store, Factory: &wifFactoryReader{store: store},
		Enqueuer: &wifEnqueuer{}, Budget: newWIFBudget(),
		Approvals: newWIFApprovals(), Ledger: &wifLedger{},
	})
}

func TestF21R34SecurityScanFixIgnoreReopen(t *testing.T) {
	ctx := context.Background()
	wiSvc := f21NewWorkItemService()
	enq := &wifEnqueuer{}
	ledger := &wifLedger{}
	st := security.NewMemoryStore()
	svc := security.NewService(security.Config{
		Store: st, Enqueuer: enq, WorkItems: wiSvc, Ledger: ledger,
	})
	p := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace}}

	scan, err := svc.StartScan(ctx, p, wifWorkspace, wifFactoryID)
	if err != nil || scan.Profile != "readonly" || scan.Status != "queued" {
		t.Fatalf("start scan: %+v err=%v", scan, err)
	}
	tasks := enq.recorded()
	if len(tasks) != 1 || tasks[0].Profile != "readonly" || tasks[0].RunID != scan.RunID {
		t.Fatalf("readonly worker dispatch missing: %+v", tasks)
	}

	files := map[string]string{
		"cmd/app/main.go": "api_key := \"ghp_abcdefghijklmnop123456\"\neval(input)\n",
	}
	done, err := svc.ExecuteScan(ctx, wifWorkspace, scan.ID, files)
	if err != nil || done.Status != "completed" || done.Counts["critical"] != 1 || done.Counts["high"] != 1 {
		t.Fatalf("execute scan: %+v err=%v", done, err)
	}
	findings, _ := st.ListFindings(ctx, wifWorkspace, scan.ID, "")
	if len(findings) != 2 || findings[0].Severity != "critical" || findings[0].FilePath == "" || findings[0].LineNo < 1 {
		t.Fatalf("findings must carry severity + file path: %+v", findings)
	}
	crit := findings[0]

	// Fix creates a real work item via workitem.Service.Create.
	updated, wi, err := svc.Fix(ctx, p, wifWorkspace, crit.ID, wifFactoryID)
	if err != nil || updated.Status != "fixing" || updated.FixWorkItemID != wi.ID || !strings.HasPrefix(wi.ID, "wi_") {
		t.Fatalf("fix: finding=%+v wi=%+v err=%v", updated, wi, err)
	}
	storedWI, err := wiSvc.Get(ctx, wi.ID)
	if err != nil || storedWI.SourceRef["finding_id"] != crit.ID {
		t.Fatalf("work item not persisted via workitem.Service.Create: %+v err=%v", storedWI, err)
	}

	// Ignore requires reason; console state unchanged on missing reason.
	if _, err := svc.Ignore(ctx, p, wifWorkspace, crit.ID, ""); err != security.ErrReasonRequired {
		t.Fatalf("ignore without reason must fail: %v", err)
	}
	unchanged, _ := st.GetFinding(ctx, wifWorkspace, crit.ID)
	if unchanged.Status != "fixing" {
		t.Fatalf("failed ignore changed status: %+v", unchanged)
	}
	ignored, err := svc.Ignore(ctx, p, wifWorkspace, crit.ID, "false positive: contact alice@example.com")
	if err != nil || ignored.Status != "ignored" || ignored.IgnoreReason == "" {
		t.Fatalf("ignore: %+v err=%v", ignored, err)
	}
	if _, err := svc.Reopen(ctx, p, wifWorkspace, crit.ID); err != nil {
		t.Fatal(err)
	}
	actions := ledger.actions()
	found := map[string]bool{}
	for _, a := range actions {
		found[a] = true
	}
	if !found["security.finding.ignored"] || !found["security.finding.reopened"] {
		t.Fatalf("audit ledger missing ignore/reopen: %+v", actions)
	}
}
