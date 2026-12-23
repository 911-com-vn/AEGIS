package backups

import (
	"context"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/workspace/data"
)

type memoryAutomations struct {
	rows  []AutomationRecord
	clone []AutomationRecord
}

func (m *memoryAutomations) ListByWorkspace(_ context.Context, ws string) ([]AutomationRecord, error) {
	out := []AutomationRecord{}
	for _, r := range m.rows {
		if r.WorkspaceID == ws {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memoryAutomations) CloneRecords(_ context.Context, records []AutomationRecord) error {
	m.clone = append(m.clone, records...)
	return nil
}

func newBackupFixture() (*Service, *data.MemoryStore, *memoryAutomations) {
	dataStore := data.NewMemoryStore()
	autos := &memoryAutomations{rows: []AutomationRecord{
		{ID: "aut_1", WorkspaceID: "ws_a", Name: "notify", Enabled: true},
	}}
	svc := &Service{
		Data: dataStore, Snapshots: NewMemorySnapshotStore(),
		Blobs: NewMemoryBlobStore(), Automations: autos,
		Now: func() time.Time { return time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC) },
	}
	return svc, dataStore, autos
}

func seedWorkspace(t *testing.T, ds *data.MemoryStore, ws string) (string, string) {
	t.Helper()
	ctx := context.Background()
	p := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{ws}}
	svc := &data.Service{Store: ds}
	_, err := svc.CreateTable(ctx, p, ws, "tasks", "Tasks", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.CreateField(ctx, p, ws, "tasks", data.Field{Name: "title", FieldType: "text"}); err != nil {
		t.Fatal(err)
	}
	r1, err := svc.CreateRecord(ctx, p, ws, "tasks", map[string]any{"title": "A"})
	if err != nil {
		t.Fatal(err)
	}
	r2, err := svc.CreateRecord(ctx, p, ws, "tasks", map[string]any{"title": "B"})
	if err != nil {
		t.Fatal(err)
	}
	return r1.ID, r2.ID
}

func TestRestorePreviewAndAlwaysCapturesSafetySnapshot(t *testing.T) {
	ctx := context.Background()
	svc, ds, _ := newBackupFixture()
	_, _ = seedWorkspace(t, ds, "ws_a")
	sn, err := svc.Snapshot(ctx, "ws_a", "named-v1", KindManual, "usr_alice")
	if err != nil || sn.RecordCount != 2 || sn.TableCount != 1 {
		t.Fatalf("snapshot: %+v err=%v", sn, err)
	}

	// Mutate workspace after snapshot.
	p := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}}
	dSvc := &data.Service{Store: ds}
	recs, _ := dSvc.ListRecords(ctx, p, "ws_a", "tasks")
	if err := dSvc.DeleteRecord(ctx, p, "ws_a", "tasks", recs[0].ID); err != nil {
		t.Fatal(err)
	}

	preview, err := svc.Restore(ctx, "ws_a", sn.ID, true, "usr_alice")
	if err != nil || !preview.Preview || preview.RecordCount != 2 || preview.SafetySnapshotID != "" {
		t.Fatalf("preview: %+v err=%v", preview, err)
	}
	recsAfterPreview, _ := dSvc.ListRecords(ctx, p, "ws_a", "tasks")
	if len(recsAfterPreview) != 1 {
		t.Fatal("preview mutated workspace")
	}

	applied, err := svc.Restore(ctx, "ws_a", sn.ID, false, "usr_alice")
	if err != nil || applied.Preview || applied.SafetySnapshotID == "" {
		t.Fatalf("restore: %+v err=%v", applied, err)
	}
	safety, err := svc.Snapshots.Get(ctx, "ws_a", applied.SafetySnapshotID)
	if err != nil || safety.Kind != KindPreRestoreSafe || safety.RecordCount != 1 {
		t.Fatalf("safety snapshot: %+v err=%v", safety, err)
	}
	recsAfter, _ := dSvc.ListRecords(ctx, p, "ws_a", "tasks")
	if len(recsAfter) != 2 {
		t.Fatalf("records after restore = %d, want 2", len(recsAfter))
	}
	if _, err := svc.Snapshots.Get(ctx, "ws_b", sn.ID); err != ErrNotFound {
		t.Fatalf("cross-workspace snapshot must be not_found: %v", err)
	}
}

func TestSafeCloneRecordHistorySwitchesAndUnpublishedAutomations(t *testing.T) {
	ctx := context.Background()
	svc, ds, autos := newBackupFixture()
	_, _ = seedWorkspace(t, ds, "ws_a")

	// Clone with copy_records=false, copy_history=false.
	res, err := svc.Clone(ctx, "ws_a", "ws_b", CloneOptions{}, "usr_alice")
	if err != nil || res.RecordCount != 0 || res.TableCount != 1 || res.AutomationCount != 1 {
		t.Fatalf("clone(no records): %+v err=%v", res, err)
	}
	if len(autos.clone) != 1 || autos.clone[0].Enabled || autos.clone[0].WorkspaceID != "ws_b" {
		t.Fatalf("cloned automation must be unpublished: %+v", autos.clone)
	}

	// Clone with copy_records=true, copy_history=true.
	res2, err := svc.Clone(ctx, "ws_a", "ws_c", CloneOptions{CopyRecords: true, CopyHistory: true}, "usr_alice")
	if err != nil || res2.RecordCount != 2 {
		t.Fatalf("clone(with records): %+v err=%v", res2, err)
	}
	p := auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_c"}}
	dSvc := &data.Service{Store: ds}
	recs, err := dSvc.ListRecords(ctx, p, "ws_c", "tasks")
	if err != nil || len(recs) != 2 {
		t.Fatalf("cloned records: %d err=%v", len(recs), err)
	}
	loaded, _ := ds.LoadWorkspace(ctx, "ws_c")
	if len(loaded.Outbox) != 2 {
		t.Fatalf("cloned outbox history = %d, want 2", len(loaded.Outbox))
	}
	for _, o := range loaded.Outbox {
		if o.WorkspaceID != "ws_c" || o.TableSlug != "tasks" {
			t.Fatalf("outbox not remapped: %+v", o)
		}
	}
	if _, err := svc.Clone(ctx, "ws_a", "ws_c", CloneOptions{}, "usr_alice"); err != ErrTargetNotEmpty {
		t.Fatalf("clone into non-empty workspace must fail: %v", err)
	}
}
