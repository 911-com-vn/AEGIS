package router

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/gofiber/fiber/v3"
)

// RegisterRuntimeRecoveryRoutes mounts Work Item Dependencies (#7) and
// Budget Resume Continuation (#9) endpoints (Paperclip Wave 7).
func RegisterRuntimeRecoveryRoutes(
	api fiber.Router,
	deps *workitem.DependencyGraph,
	ledger audit.Ledger,
) {
	RegisterRuntimeRecoveryRoutesWithLookup(api, nil, deps, ledger)
}

// RegisterRuntimeRecoveryRoutesWithLookup mounts Wave 7 routes with workspace
// ACL verification on every work item ID and human-only budget resume control.
func RegisterRuntimeRecoveryRoutesWithLookup(
	api fiber.Router,
	lookup WorkItemLookup,
	deps *workitem.DependencyGraph,
	ledger audit.Ledger,
) {
	if api == nil || deps == nil {
		return
	}

	resolveWorkItemWorkspace := func(c fiber.Ctx, workItemID string) (auth.Principal, string, bool) {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			_ = c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
			return auth.Principal{}, "", false
		}
		if lookup != nil {
			wi, err := lookup.Get(c.Context(), workItemID)
			if err != nil || !p.HasWorkspaceAccess(wi.WorkspaceID) {
				_ = c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "work_item_not_found"})
				return auth.Principal{}, "", false
			}
			c.Locals("audit.workspace_id", wi.WorkspaceID)
			return p, wi.WorkspaceID, true
		}
		return p, "*", true
	}

	api.Get("/work-items/:id/dependencies", authz.RequireScope(authz.ScopeWorkItemRead), func(c fiber.Ctx) error {
		if _, _, ok := resolveWorkItemWorkspace(c, c.Params("id")); !ok {
			return nil
		}
		return c.JSON(fiber.Map{"work_item_id": c.Params("id"), "depends_on": deps.Dependencies(c.Params("id"))})
	})

	api.Post("/work-items/:id/dependencies", authz.RequireScope(authz.ScopeWorkItemWrite), func(c fiber.Ctx) error {
		p, _, ok := resolveWorkItemWorkspace(c, c.Params("id"))
		if !ok {
			return nil
		}
		var body struct {
			DependsOnID string `json:"depends_on_id"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.DependsOnID) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "depends_on_id_required"})
		}
		depID := strings.TrimSpace(body.DependsOnID)
		if lookup != nil {
			depWI, err := lookup.Get(c.Context(), depID)
			if err != nil || !p.HasWorkspaceAccess(depWI.WorkspaceID) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "work_item_not_found"})
			}
		}
		if err := deps.Add(c.Params("id"), depID); err != nil {
			if errors.Is(err, workitem.ErrDependencyCycle) || errors.Is(err, workitem.ErrSelfDependency) {
				return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"work_item_id": c.Params("id"), "depends_on": deps.Dependencies(c.Params("id"))})
	})

	api.Delete("/work-items/:id/dependencies/:depId", authz.RequireScope(authz.ScopeWorkItemWrite), func(c fiber.Ctx) error {
		if _, _, ok := resolveWorkItemWorkspace(c, c.Params("id")); !ok {
			return nil
		}
		deps.Remove(c.Params("id"), c.Params("depId"))
		return c.JSON(fiber.Map{"ok": true, "depends_on": deps.Dependencies(c.Params("id"))})
	})

	api.Post("/work-items/:id/budget-resume", authz.RequireScope(authz.ScopeWorkItemWrite), func(c fiber.Ctx) error {
		p, wsID, ok := resolveWorkItemWorkspace(c, c.Params("id"))
		if !ok {
			return nil
		}
		if p.Kind != auth.KindHuman {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "agent_cannot_resume_budget"})
		}
		var body struct {
			SpentTenths    int64 `json:"spent_tenths"`
			NewLimitTenths int64 `json:"new_limit_tenths"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		now := time.Now().UTC()
		dec := budget.EvaluateBudgetResume(body.SpentTenths, body.NewLimitTenths, &now)
		if !dec.CanResume {
			return c.Status(http.StatusUnprocessableEntity).JSON(dec)
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  now,
				WorkspaceID: wsID,
				PrincipalID: p.ID,
				Action:      "work_item.budget.resume",
				Command:     c.Params("id"),
				Outcome:     "ok",
			})
		}
		return c.JSON(dec)
	})
}
