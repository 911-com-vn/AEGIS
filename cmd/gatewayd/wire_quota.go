package main

import (
	"context"
	"encoding/json"
	"log"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// stageResult is what the work item learns from the last event of its run: the
// harness result, or that the engine is out of quota. Only what the provider or
// the engine's CLI said itself counts (node-daemon/diagnostics.mjs).
func stageResult(ev gateway.RunEvent) (output map[string]any, errCode string) {
	if ev.State == "failed" {
		var data struct {
			Engine     string `json:"engine"`
			Diagnostic struct {
				Category string `json:"category"`
				Source   string `json:"source"`
				ResetsAt string `json:"resets_at"`
			} `json:"diagnostic"`
		}
		d := &data.Diagnostic
		if json.Unmarshal(ev.Data, &data) == nil && d.Category == "quota" && d.Source == "provider" && worker.ValidEngine(data.Engine) {
			return workitem.QuotaOutput(data.Engine, d.ResetsAt), workitem.ErrProviderQuota
		}
	}
	return workitem.HarnessVerifyPayloadFromJSON(ev.Data), ev.ErrCode
}

// quotaCronOption skips scheduled work whose first stage could only wait.
func quotaCronOption(items *workitem.Service) automation.CronOption {
	return automation.WithStartHold(func(ctx context.Context, a automation.FactoryAutomation) string {
		why := items.StartHold(ctx, a.FactoryID, a.TargetStage)
		if why != "" {
			log.Printf("gatewayd: scheduled work %s of %s skipped: %s", a.ID, a.FactoryID, why)
		}
		return why
	})
}
