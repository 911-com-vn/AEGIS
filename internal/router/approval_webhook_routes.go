// F5-Δ1: decisions taken by configured external systems.
package router

import (
	"errors"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/capability"
	"github.com/gofiber/fiber/v3"
)

// RegisterApprovalDecisionWebhook mounts the signed decision webhook on the app
// root. Register it BEFORE the bearer group and before the F19 webhook routes.
func RegisterApprovalDecisionWebhook(app *fiber.App, deciders map[string]approval.ExternalDecider, store ApprovalStore, ledger audit.Ledger) {
	approval.RegisterDecisionWebhook(app, deciders, nil, func(c fiber.Ctx, d approval.ExternalDecider, in approval.ExternalDecision) error {
		return applyExternalDecision(c, store, ledger, d, in)
	})
}

func applyExternalDecision(c fiber.Ctx, store ApprovalStore, ledger audit.Ledger, d approval.ExternalDecider, in approval.ExternalDecision) error {
	reply := func(status int, code string) error {
		return c.Status(status).JSON(fiber.Map{"error": code})
	}
	a, err := store.Get(c.Context(), in.ApprovalID)
	var fe *fiber.Error
	switch {
	case errors.Is(err, approval.ErrApprovalNotFound), errors.As(err, &fe) && fe.Code == fiber.StatusNotFound:
		return reply(fiber.StatusNotFound, "approval_not_found")
	case err != nil:
		return reply(fiber.StatusServiceUnavailable, "approvals unavailable")
	case a.WorkspaceID != d.WorkspaceID:
		return reply(fiber.StatusNotFound, "approval_not_found")
	case !d.Allows(a, in.Decision):
		return reply(fiber.StatusForbidden, "decision_not_allowed")
	}

	decidedBy := "ext:" + d.ID
	want := capability.ApprovalDenied
	if in.Decision == approval.ExternalApprove {
		want = capability.ApprovalApproved
	}
	done := func() error {
		return c.JSON(fiber.Map{"approval_id": a.ID, "state": a.State, "decision_by": a.DecisionBy})
	}
	before := a
	a.MarkExpiredIfDue()
	if a.State.Terminal() {
		// A retry of the decision that was applied is not a conflict.
		if a.State == want && a.DecisionBy == decidedBy {
			return done()
		}
		return reply(fiber.StatusConflict, "approval_already_decided")
	}
	reason := in.Reason
	if in.Actor != "" {
		reason += " (actor: " + in.Actor + ")"
	}
	action := "approval.deny"
	if want == capability.ApprovalApproved {
		action, err = "approval.approve", a.Approve(decidedBy, reason, c.Context())
	} else {
		err = a.Deny(decidedBy, reason, c.Context())
	}
	if err != nil {
		return reply(fiber.StatusConflict, "approval_already_decided")
	}
	if ok, werr := commitDecision(c, store, ledger, a, before, action, decidedBy, ""); !ok {
		return werr
	}
	return done()
}
