package router

import (
	"context"
	"encoding/json"
	"fmt"
	"html/template"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/capability"
	"github.com/gofiber/fiber/v3"
)

// CreateApprovalRequest is the body of POST /api/v1/approvals.
type CreateApprovalRequest struct {
	Action      string                `json:"action"`
	RiskClass   capability.RiskClass  `json:"risk_class"`
	PrincipalID string                `json:"principal_id"`
	WorkspaceID string                `json:"workspace_id"`
	TaskID      string                `json:"task_id,omitempty"`
	RunID       string                `json:"run_id,omitempty"`
	Payload     map[string]any        `json:"payload,omitempty"`
	TTLSeconds  int                   `json:"ttl_seconds,omitempty"`
}

// DecisionRequest is the body of POST /api/v1/approvals/:id/decision.
type DecisionRequest struct {
	Decision string `json:"decision"` // "approve" | "deny"
	Reason   string `json:"reason,omitempty"`
}

// RegisterApprovalRoutes attaches /api/v1/approvals.
// store is the persistence layer (interface so tests can inject in-memory).
type ApprovalStore interface {
	Create(ctx context.Context, a capability.Approval) error
	Get(ctx context.Context, id string) (capability.Approval, error)
	List(ctx context.Context, state capability.ApprovalState, workspace string) ([]capability.Approval, error)
}

func RegisterApprovalRoutes(api fiber.Router, store ApprovalStore, ledger audit.Ledger) {
	api.Post("/approvals", func(c fiber.Ctx) error {
		var req CreateApprovalRequest
		if err := json.Unmarshal(c.Body(), &req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
		}
		if !req.RiskClass.Valid() {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid risk_class"})
		}
		ttl := time.Duration(req.TTLSeconds) * time.Second
		if ttl <= 0 {
			ttl = 1 * time.Hour
		}
		a := capability.Approval{
			ID:          fmt.Sprintf("apr_%d", time.Now().UnixNano()),
			TaskID:      req.TaskID,
			RunID:       req.RunID,
			PrincipalID: req.PrincipalID,
			WorkspaceID: req.WorkspaceID,
			Action:      req.Action,
			RiskClass:   req.RiskClass,
			Payload:     req.Payload,
			State:       capability.ApprovalPending,
			ExpiresAt:   time.Now().Add(ttl),
			CreatedAt:   time.Now(),
		}
		if err := store.Create(c.Context(), a); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), auditEventFor(a, "approval.create", a.PrincipalID))
		}
		return c.Status(fiber.StatusCreated).JSON(a)
	})

	api.Post("/approvals/:id/decision", func(c fiber.Ctx) error {
		id := c.Params("id")
		var req DecisionRequest
		if err := json.Unmarshal(c.Body(), &req); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "bad json"})
		}
		a, err := store.Get(c.Context(), id)
		if err != nil {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		a.MarkExpiredIfDue()
		var action string
		switch req.Decision {
		case "approve":
			if err := a.Approve("usr_webhook", req.Reason, c.Context()); err != nil {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": err.Error()})
			}
			action = "approval.approve"
		case "deny":
			if err := a.Deny("usr_webhook", req.Reason, c.Context()); err != nil {
				return c.Status(fiber.StatusConflict).JSON(fiber.Map{"error": err.Error()})
			}
			action = "approval.deny"
			// F4 design D4: rejection propagates as run.cancel via F7 NATS subject.
			if a.RunID != "" {
				_ = emitRunCancel(c.Context(), a.WorkspaceID, a.RunID)
			}
		default:
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "decision must be approve|deny"})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), auditEventFor(a, action, a.DecisionBy))
		}
		return c.JSON(a)
	})

	api.Get("/approvals", func(c fiber.Ctx) error {
		ws := c.Query("workspace_id")
		state := capability.ApprovalState(c.Query("state"))
		items, err := store.List(c.Context(), state, ws)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": items})
	})
}

// emitRunCancel posts a F7-compatible cancellation event. F7 already
// subscribes to aegis.v1.<ws>.run.>; we just publish on the same subject.
// Implementation: in this task, just log; F5 will own the actual NATS producer.
func emitRunCancel(ctx context.Context, workspaceID, runID string) error {
	_ = ctx
	_ = workspaceID
	_ = runID
	// Future: NATS publish to aegis.v1.<workspaceID>.run.<runID>.cancel
	return nil
}

// auditEventFor is a stub; F3's audit middleware (passed in via Capability/AuditSink) handles real records.
func auditEventFor(a capability.Approval, action, principalID string) audit.Event {
	return audit.Event{
		OccurredAt:  time.Now(),
		WorkspaceID: a.WorkspaceID,
		PrincipalID: principalID,
		Action:      action,
		Outcome:     "ok",
		ApprovalID:  a.ID,
	}
}

// approvalListTmpl renders the /admin/approvals page using html/template
// (stdlib, no JS framework) per F4 design D3. The template is intentionally
// minimal — a single table with per-row Approve / Deny form buttons.
var approvalListTmpl = template.Must(template.New("approvals").Parse(`<!doctype html>
<html><head><title>Pending approvals</title></head>
<body>
<h1>Pending approvals</h1>
{{if not .Items}}<p>None.</p>{{else}}
<table border="1">
<tr><th>ID</th><th>State</th><th>Risk</th><th>Action</th><th>Workspace</th><th>Principal</th><th>Decision</th></tr>
{{range .Items}}
<tr>
  <td><code>{{.ID}}</code></td>
  <td>{{.State}}</td>
  <td>{{.RiskClass}}</td>
  <td>{{.Action}}</td>
  <td>{{.WorkspaceID}}</td>
  <td>{{.PrincipalID}}</td>
  <td>
    <form method="post" action="/admin/approvals/{{.ID}}/decide" style="display:inline">
      <button name="decision" value="approve">Approve</button>
    </form>
    <form method="post" action="/admin/approvals/{{.ID}}/decide" style="display:inline">
      <button name="decision" value="deny">Deny</button>
    </form>
  </td>
</tr>
{{end}}
</table>
{{end}}
</body></html>
`))

// RegisterApprovalRoutesUI attaches the /admin/approvals HTML UI on the
// supplied Fiber app. This is intentionally anonymous (no auth) per F3.5
// / F4 design D3 — internal admin only. Production deployment must be
// behind a VPN / SSO gateway.
func RegisterApprovalRoutesUI(app *fiber.App, store ApprovalStore) {
	app.Get("/admin/approvals", func(c fiber.Ctx) error {
		ws := c.Query("workspace_id")
		state := capability.ApprovalState(c.Query("state"))
		items, err := store.List(c.Context(), state, ws)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).SendString(err.Error())
		}
		c.Type("html")
		return approvalListTmpl.Execute(c, fiber.Map{"Items": items})
	})

	app.Post("/admin/approvals/:id/decide", func(c fiber.Ctx) error {
		id := c.Params("id")
		decision := c.FormValue("decision")
		reason := c.FormValue("reason")
		a, err := store.Get(c.Context(), id)
		if err != nil {
			return c.Status(fiber.StatusNotFound).SendString(err.Error())
		}
		if decision == "approve" {
			_ = a.Approve("usr_webui", reason, c.Context())
		} else {
			_ = a.Deny("usr_webui", reason, c.Context())
			// F4 design D4: rejection propagates as run.cancel via F7 NATS subject.
			if a.RunID != "" {
				_ = emitRunCancel(c.Context(), a.WorkspaceID, a.RunID)
			}
		}
		return c.Redirect().To("/admin/approvals")
	})
}
