package main

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/router"
)

// escalationBaseTime resolves each pending approval's real CreatedAt timestamp
// from the store so the 1h -> 4h (manager) -> 24h (auto-deny) escalation chain
// computes true approval age instead of always seeing ~0ms elapsed.
// Returning a zero time.Time signals SourceFromStore.Pending to skip the item
// on a transient lookup failure rather than auto-denying prematurely.
func escalationBaseTime(store approvalStoreWithPending) func(string) time.Time {
	return func(id string) time.Time {
		if store == nil || id == "" {
			return time.Time{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		ap, err := store.Get(ctx, id)
		if err != nil {
			log.Printf("escalation-worker: lookup CreatedAt for %s failed: %v", id, err)
			return time.Time{}
		}
		if ap.CreatedAt.IsZero() {
			return time.Time{}
		}
		return ap.CreatedAt
	}
}

// escalationTransition wires the side-effects for F5 escalation transitions:
//   - StageManager (T+4h): notify workspace on-call via notifier + audit event
//   - StageAutoDeny (T+24h): deny approval, update card, emit run.cancel + audit
func escalationTransition(store approvalStoreWithPending, escLedger audit.Ledger, notifier approval.Notifier) approval.TransitionFn {
	return func(ctx context.Context, id string, from, to approval.Stage) {
		switch to {
		case approval.StageManager:
			ap, err := store.Get(ctx, id)
			if err != nil {
				log.Printf("escalation-worker: manager escalation lookup %s: %v", id, err)
				return
			}
			if notifier != nil {
				body, _ := json.Marshal(map[string]any{
					"approval_id":  ap.ID,
					"run_id":       ap.RunID,
					"workspace_id": ap.WorkspaceID,
					"principal_id": ap.PrincipalID,
					"action":       ap.Action,
					"risk_class":   ap.RiskClass,
					"from_stage":   from,
					"to_stage":     to,
					"created_at":   ap.CreatedAt,
				})
				if nerr := notifier.Send(ctx, ap.WorkspaceID, "approval.escalated", body); nerr != nil {
					log.Printf("escalation-worker: manager notify %s: %v", id, nerr)
				}
			}
			if escLedger != nil {
				_, _ = escLedger.Append(ctx, audit.Event{
					OccurredAt:  time.Now(),
					WorkspaceID: ap.WorkspaceID,
					PrincipalID: "system:escalation",
					Action:      "approval.escalated",
					Outcome:     "escalated",
					ApprovalID:  ap.ID,
				})
			}
			log.Printf("escalation-worker: %s escalated from %s to %s (workspace %s)", id, from, to, ap.WorkspaceID)

		case approval.StageAutoDeny:
			// On StageAutoDeny: pull the approval, deny it, and publish a
			// run.cancel on NATS. F4 design D4 + F7 interceptor.
			ap, err := store.Get(ctx, id)
			if err != nil {
				log.Printf("escalation-worker: auto-deny lookup %s: %v", id, err)
				return
			}
			// P1-F5: pass a real ctx to ap.Deny (was nil; bypasses any
			// context-aware validation in cap.Approval.Deny).
			_ = ap.Deny("system:escalation", "24h auto-deny (F5 escalation chain)", ctx)
			_ = store.Update(ctx, ap)
			if router.ApprovalCardHook != nil {
				router.ApprovalCardHook(ctx, ap, "expired")
			}
			if ap.RunID != "" && ap.Action != "mcp.tool" { // one refused tool call does not end a run
				_ = router.EmitRunCancel(ctx, ap.WorkspaceID, ap.RunID)
			}
			// F5 escalation transition MUST be audit-logged per the F0-F11
			// review item C5. The event is appended to the same ledger that
			// records HTTP requests; VerifyChain (cmd/aegis-cli audit
			// verify) can confirm byte-by-byte integrity.
			if escLedger != nil {
				_, _ = escLedger.Append(ctx, audit.Event{
					OccurredAt:  time.Now(),
					WorkspaceID: ap.WorkspaceID,
					PrincipalID: "system:escalation",
					Action:      "approval.auto_deny",
					Outcome:     "auto_deny",
					ApprovalID:  ap.ID,
				})
			}
			log.Printf("escalation-worker: %s auto-deny at stage %s (originating principal %s)", id, from, ap.PrincipalID)
		}
	}
}
