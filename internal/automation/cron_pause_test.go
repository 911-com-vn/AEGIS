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
