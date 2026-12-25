// F5-Δ1 wiring: external deciders, and telling them a factory gate is waiting.
package main

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/workitem"
)

func loadApprovalDeciders(cfg *approval.RoutingConfig) map[string]approval.ExternalDecider {
	deciders, errs := cfg.Deciders(os.Getenv)
	for _, err := range errs {
		log.Printf("gatewayd: F5 %v", err)
	}
	if len(deciders) > 0 {
		log.Printf("gatewayd: F5 decision webhook on for %d external decider(s)", len(deciders))
	}
	return deciders
}

// gateNotifier announces factory gates. They are written straight to the
// store, past the API route that sends approval.pending.
type gateNotifier struct {
	workitem.ApprovalCreator
	notifier approval.Notifier
}

func notifyGates(store workitem.ApprovalCreator, n approval.Notifier) workitem.ApprovalCreator {
	return gateNotifier{ApprovalCreator: store, notifier: n}
}

func (g gateNotifier) Create(ctx context.Context, a capability.Approval) error {
	if err := g.ApprovalCreator.Create(ctx, a); err != nil {
		return err
	}
	if a.Action != "factory.gate" || g.notifier == nil {
		return nil
	}
	body, err := json.Marshal(map[string]any{
		"event": "approval.pending", "approval_id": a.ID, "workspace_id": a.WorkspaceID,
		"action": a.Action, "risk_class": a.RiskClass, "work_item_id": a.Payload["work_item_id"],
		"stage": a.Payload["stage"], "gate": a.Payload["gate"],
	})
	if err != nil {
		return nil
	}
	// Not inside the work item's transaction, and never a reason to fail it.
	go func() {
		sctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if err := g.notifier.Send(sctx, a.WorkspaceID, "approval.pending", body); err != nil {
			log.Printf("gatewayd: F5 gate notification %s: %v", a.ID, err)
		}
	}()
	return nil
}
