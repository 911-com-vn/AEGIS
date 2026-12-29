package automation

import (
	"context"
	"testing"
	"time"
)

func TestCronTickSkipsPausedFactory(t *testing.T) {
	now := time.Date(2026, 12, 27, 7, 0, 10, 0, time.UTC)
	store := NewMemoryCronStore(
		FactoryAutomation{
			ID: "auto_paused", FactoryID: "fac_paused", WorkspaceID: "ws_1", Enabled: true,
			TriggerSpec: map[string]any{"schedule": map[string]any{"cron": "0 7 * * *"}},
		},
		FactoryAutomation{
			ID: "auto_active", FactoryID: "fac_active", WorkspaceID: "ws_1", Enabled: true,
			TriggerSpec: map[string]any{"schedule": map[string]any{"cron": "0 7 * * *"}},
		},
	)
	var created []string
	skipped := map[string]string{}
	fired, err := CronTick(
		context.Background(),
		store,
		func(_ context.Context, a FactoryAutomation, _ string, _ time.Time) error {
			created = append(created, a.ID)
			return nil
		},
		nil,
		now,
		WithFactoryPauseChecker(func(_ context.Context, facID string) bool { return facID == "fac_paused" }),
		WithCronSkipRecorder(func(_ context.Context, autoID, reason string) { skipped[autoID] = reason }),
	)
	if err != nil {
		t.Fatalf("CronTick: %v", err)
	}
	if fired != 1 || len(created) != 1 || created[0] != "auto_active" {
		t.Fatalf("expected only auto_active to fire, got fired=%d created=%v", fired, created)
	}
	if skipped["auto_paused"] != "factory_paused" {
		t.Fatalf("expected factory_paused skip reason, got %v", skipped)
	}
}

func TestCronTickStartsNothingThatCouldOnlyWait(t *testing.T) {
	now := time.Date(2026, 9, 14, 10, 0, 30, 0, time.UTC)
	spec := map[string]any{"schedule": map[string]any{"cron": "* * * * *"}}
	store := NewMemoryCronStore(
		FactoryAutomation{ID: "auto_held", FactoryID: "fac", TargetStage: "scan", Enabled: true, TriggerSpec: spec},
		FactoryAutomation{ID: "auto_free", FactoryID: "fac", TargetStage: "tidy", Enabled: true, TriggerSpec: spec},
	)
	var created []string
	create := func(_ context.Context, a FactoryAutomation, _ string, _ time.Time) error {
		created = append(created, a.ID)
		return nil
	}
	hold := WithStartHold(func(_ context.Context, a FactoryAutomation) string {
		if a.TargetStage == "scan" {
			return "claude is out of quota"
		}
		return ""
	})
	if _, err := CronTick(t.Context(), store, create, nil, now, hold); err != nil || len(created) != 1 || created[0] != "auto_free" {
		t.Fatalf("created = %v, err = %v", created, err)
	}
	if a, _ := store.Get("auto_held"); a.LastOccurrence != "" {
		t.Errorf("the held occurrence counts as fired: %q", a.LastOccurrence)
	}
}
