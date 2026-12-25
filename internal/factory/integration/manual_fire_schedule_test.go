package integration

import (
	"context"
	"fmt"
	"testing"

	"github.com/aegis/aegis/internal/factory/workitem"
)

type scheduleFireCreator struct {
	inputs []workitem.CreateInput
}

func (c *scheduleFireCreator) Create(_ context.Context, in workitem.CreateInput) (workitem.WorkItem, bool, error) {
	c.inputs = append(c.inputs, in)
	return workitem.WorkItem{
		ID:          fmt.Sprintf("wi_sched_%d", len(c.inputs)),
		FactoryID:   in.FactoryID,
		WorkspaceID: in.WorkspaceID,
		Source:      in.Source,
		State:       workitem.StateQueued,
	}, false, nil
}

func TestCreateInputForEvent_ScheduleProvider(t *testing.T) {
	auto := AutomationRow{
		AutomationID:         "aut_fac_1_nightly_0",
		FactoryID:            "fac_0123456789ABCDEFGHJKMNPQRS",
		WorkspaceID:          "ws_default",
		Name:                 "nightly",
		Enabled:              true,
		TriggerKind:          "cron",
		TriggerSpec:          map[string]any{"provider": "schedule", "event": "cron_fired", "trigger_index": 0},
		TargetWorker:         "foreman",
		DefinitionSnapshotID: "fdef_0123456789ABCDEFGHJKMNPQRS",
	}
	ev := Event{
		Source:     "schedule",
		Provider:   "schedule",
		EventKind:  "schedule.cron_fired",
		DeliveryID: "sched-dlv-1",
	}
	in, err := CreateInputForEvent(ev, auto, "dlv_sched_1")
	if err != nil {
		t.Fatalf("CreateInputForEvent(schedule): %v", err)
	}
	if in.Source != "cron" {
		t.Fatalf("expected Source 'cron', got %q", in.Source)
	}
	if in.SourceRef["provider"] != "schedule" {
		t.Fatalf("expected SourceRef.provider 'schedule', got %v", in.SourceRef["provider"])
	}
}

func TestExecuteManualFire_ScheduleAutomationTestAndLive(t *testing.T) {
	auto := AutomationRow{
		AutomationID:         "aut_fac_1_nightly_0",
		FactoryID:            "fac_0123456789ABCDEFGHJKMNPQRS",
		WorkspaceID:          "ws_default",
		Name:                 "nightly",
		Enabled:              true,
		TriggerKind:          "cron",
		TriggerSpec:          map[string]any{"provider": "schedule", "event": "cron_fired", "trigger_index": 0},
		TargetWorker:         "foreman",
		DefinitionSnapshotID: "fdef_0123456789ABCDEFGHJKMNPQRS",
	}
	store := NewMemoryDeliveryStore()
	creator := &scheduleFireCreator{}

	// Mode: test
	testRes, err := ExecuteManualFire(context.Background(), ManualFireInput{
		Automation:  auto,
		WorkspaceID: auto.WorkspaceID,
		FactoryID:   auto.FactoryID,
		PrincipalID: "usr_dev",
		Options: FireOptions{
			DeliveryKey: "fire-test-1",
			Mode:        "test",
		},
		Store:   store,
		Creator: creator,
	})
	if err != nil {
		t.Fatalf("ExecuteManualFire(test): %v", err)
	}
	if testRes.Fired != 1 || !testRes.IsTest || testRes.Mode != "test" || len(testRes.WorkItemIDs) != 1 {
		t.Fatalf("unexpected test fire result: %+v", testRes)
	}

	// Mode: live
	liveRes, err := ExecuteManualFire(context.Background(), ManualFireInput{
		Automation:  auto,
		WorkspaceID: auto.WorkspaceID,
		FactoryID:   auto.FactoryID,
		PrincipalID: "usr_dev",
		Options: FireOptions{
			DeliveryKey: "fire-live-1",
			Mode:        "live",
		},
		Store:   store,
		Creator: creator,
	})
	if err != nil {
		t.Fatalf("ExecuteManualFire(live): %v", err)
	}
	if liveRes.Fired != 1 || liveRes.IsTest || liveRes.Mode != "live" || len(liveRes.WorkItemIDs) != 1 {
		t.Fatalf("unexpected live fire result: %+v", liveRes)
	}

	if len(creator.inputs) != 2 {
		t.Fatalf("expected 2 created work items, got %d", len(creator.inputs))
	}
	for i, in := range creator.inputs {
		if in.Source != "automation" {
			t.Fatalf("item %d expected work_item.Source 'automation', got %q", i, in.Source)
		}
		if in.SourceRef["provider"] != "schedule" {
			t.Fatalf("item %d expected SourceRef.provider 'schedule', got %v", i, in.SourceRef["provider"])
		}
	}
}
