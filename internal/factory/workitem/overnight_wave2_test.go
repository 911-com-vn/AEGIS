package workitem

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
)

func newStrictTestService(files map[string]string) (*Service, *wifStore) {
	store := newWIFStore()
	store.addFactory(definition.Factory{
		ID: wifFactoryID, WorkspaceID: wifWorkspace, Name: "Strict factory",
		Alias: "strict-factory", Source: "managed", SyncMode: "manual",
		DefinitionID: wifSnapshotID, CreatedBy: "usr_alice",
	})
	store.addSnapshot(wifSnapshot(wifSnapshotID, files))
	svc := NewService(Config{
		Store:     store,
		Factory:   &wifFactoryReader{store: store},
		Enqueuer:  &wifEnqueuer{},
		Budget:    newWIFBudget(),
		Approvals: newWIFApprovals(),
		Ledger:    &wifLedger{},
		Now:       func() time.Time { return time.Date(2026, 12, 27, 23, 0, 0, 0, time.UTC) },
	})
	return svc, store
}

func TestStrictTicketContractRejectAndParkHuman(t *testing.T) {
	ctx := context.Background()

	// 1. mode=strict, onMissing=reject rejects vague body with ErrTicketContractInvalid.
	svcReject, _ := newStrictTestService(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: strict-reject
repositories:
  - owner: acme
    name: app
workerDefaults: {}
x-aegis:
  budget:
    maxUsdPerTask: 5.0
  ticketContract:
    mode: strict
    onMissing: reject
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: implement
      prompt: Build.
      to: end
`,
		"workers/foreman/worker.md":   "---\nworkerRole: foreman\n---\nCoord.",
		"workers/implement/worker.md": "---\nworkerRole: implement\n---\nImpl.",
	})
	_, _, err := svcReject.Create(ctx, CreateInput{
		FactoryID: wifFactoryID, Title: "Make app better", Body: "Improve onboarding please",
		CreatedBy: "usr_alice", BudgetUSD: 2.0,
	})
	if !errors.Is(err, ErrTicketContractInvalid) {
		t.Fatalf("expected ErrTicketContractInvalid, got %v", err)
	}

	// Complete 4-field markdown body is accepted and stored in source_ref.ticket.
	goodBody := `
outcome: Migrate src/billing to strict TypeScript
constraints: Do not touch db/migrations or src/api
verify: npm run typecheck && npm test -- billing
budget: 90 min, maxAddedLines <= 1500
`
	wiGood, _, err := svcReject.Create(ctx, CreateInput{
		FactoryID: wifFactoryID, Title: "Billing TS", Body: goodBody,
		CreatedBy: "usr_alice", BudgetUSD: 2.0,
	})
	if err != nil {
		t.Fatalf("expected valid 4-field ticket to succeed, got %v", err)
	}
	if ticket, ok := wiGood.SourceRef["ticket"].(map[string]any); !ok || ticket["outcome"] == "" || ticket["verify"] == "" {
		t.Fatalf("expected parsed ticket in source_ref, got %+v", wiGood.SourceRef)
	}

	// 2. mode=strict, onMissing=park_human creates work item in awaiting_human with question.
	svcPark, _ := newStrictTestService(map[string]string{
		"factory.yaml": `schemaVersion: "0.2.0"
name: strict-park
repositories:
  - owner: acme
    name: app
workerDefaults: {}
x-aegis:
  budget:
    maxUsdPerTask: 5.0
  ticketContract:
    mode: strict
    onMissing: park_human
blueprint:
  worker: foreman
  start:
    to: implement
  stages:
    implement:
      worker: implement
      prompt: Build.
      to: end
`,
		"workers/foreman/worker.md":   "---\nworkerRole: foreman\n---\nCoord.",
		"workers/implement/worker.md": "---\nworkerRole: implement\n---\nImpl.",
	})
	wiParked, _, err := svcPark.Create(ctx, CreateInput{
		FactoryID: wifFactoryID, Title: "Missing verify", Body: "outcome: fix bug\nconstraints: no migrations",
		CreatedBy: "usr_alice", BudgetUSD: 2.0,
	})
	if err != nil {
		t.Fatalf("expected park_human create to succeed, got %v", err)
	}
	if wiParked.State != StateAwaitingHuman {
		t.Fatalf("expected StateAwaitingHuman, got %q", wiParked.State)
	}
}

func TestShiftWindowOvernightAndFactoryPauseDefersDispatch(t *testing.T) {
	win := ShiftWindowConfig{
		Enabled:        true,
		Timezone:       "UTC",
		DispatchStart:  "22:30",
		DispatchCutoff: "06:30",
		WeekdaysOnly:   true,
	}
	// Friday 23:00 UTC -> open
	if !win.IsDispatchOpen(time.Date(2026, 12, 25, 23, 0, 0, 0, time.UTC)) {
		t.Fatalf("expected Friday 23:00 open")
	}
	// Saturday 02:00 UTC (tail of Friday night shift) -> open
	if !win.IsDispatchOpen(time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("expected Saturday 02:00 (Friday night shift) open")
	}
	// Saturday 07:00 UTC (after cutoff) -> closed
	if win.IsDispatchOpen(time.Date(2026, 12, 26, 7, 0, 0, 0, time.UTC)) {
		t.Fatalf("expected Saturday 07:00 closed")
	}
	// Sunday 02:00 UTC (tail of Saturday night) -> closed when weekdaysOnly=true
	if win.IsDispatchOpen(time.Date(2026, 12, 27, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("expected Sunday 02:00 closed for weekdaysOnly")
	}

	// Verify svcRunStage defers dispatch when factory is paused.
	ctx := context.Background()
	h := wifNewHarness(t, wifBlueprintFiles())
	fac := h.store.factories[wifFactoryID]
	fac.Paused = true
	fac.PauseReason = "maintenance"
	h.store.addFactory(fac)

	if err := h.svc.Advance(ctx, h.wi.ID); err != nil {
		t.Fatalf("Advance paused factory: %v", err)
	}
	if len(h.enqueuer.recorded()) != 0 {
		t.Fatalf("expected 0 dispatches while factory paused, got %d", len(h.enqueuer.recorded()))
	}
	foundDeferred := false
	for _, ev := range h.store.eventsFor(h.wi.ID) {
		if ev.Type == "work_item.deferred" && ev.Payload["reason"] == "factory_paused" {
			foundDeferred = true
		}
	}
	if !foundDeferred {
		t.Fatalf("expected work_item.deferred(factory_paused) event")
	}
}
