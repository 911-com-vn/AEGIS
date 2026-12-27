package router

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/gofiber/fiber/v3"
)

// WorkItemLookup resolves a work item for workspace ACL checks before watchdog
// inspection or mutation (404 on cross-workspace access).
type WorkItemLookup interface {
	Get(ctx context.Context, id string) (workitem.WorkItem, error)
}

// RegisterWorkItemWatchdogRoutes mounts GET/PUT/DELETE /api/v1/work-items/:id/watchdog
// (Paperclip Wave 2). Writes are human-only (R17) and workspace-scoped.
func RegisterWorkItemWatchdogRoutes(
	g fiber.Router,
	lookup WorkItemLookup,
	watchdogs workitem.WatchdogStore,
	ledger audit.Ledger,
) {
	if g == nil || lookup == nil || watchdogs == nil {
		return
	}
	h := factoryHandler

	g.Get("/work-items/:id/watchdog", authz.RequireScope(authz.ScopeWorkItemRead), h(func(c fiber.Ctx) error {
		p, err := wiPrincipal(c)
		if err != nil {
			return err
		}
		wi, err := lookup.Get(c.Context(), c.Params("id"))
		if err != nil {
			return wiError(err)
		}
		if !p.HasWorkspaceAccess(wi.WorkspaceID) {
			return factoryHTTPError{http.StatusNotFound, "work_item_not_found"}
		}
		cfg, err := watchdogs.GetWatchdog(c.Context(), wi.ID)
		if errors.Is(err, workitem.ErrWatchdogNotFound) {
			return c.JSON(fiber.Map{"watchdog": nil})
		}
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"watchdog": cfg})
	}))

	g.Put("/work-items/:id/watchdog", authz.RequireScope(authz.ScopeWorkItemWrite), h(func(c fiber.Ctx) error {
		p, err := wiPrincipal(c)
		if err != nil {
			return err
		}
		// R17: agents cannot configure or alter their own watchdog.
		if p.Kind != auth.KindHuman {
			return factoryHTTPError{http.StatusForbidden, "agent_cannot_configure_watchdog"}
		}
		wi, err := lookup.Get(c.Context(), c.Params("id"))
		if err != nil {
			return wiError(err)
		}
		if !p.HasWorkspaceAccess(wi.WorkspaceID) {
			return factoryHTTPError{http.StatusNotFound, "work_item_not_found"}
		}
		var body struct {
			WatchdogWorker string `json:"watchdog_worker"`
			Instructions   string `json:"instructions"`
		}
		if err := wiDecode(c, &body); err != nil {
			return err
		}
		workerName := strings.TrimSpace(body.WatchdogWorker)
		if workerName == "" {
			return factoryHTTPError{http.StatusBadRequest, "watchdog_worker_required"}
		}
		saved, err := watchdogs.UpsertWatchdog(c.Context(), workitem.WatchdogConfig{
			WorkspaceID:    wi.WorkspaceID,
			FactoryID:      wi.FactoryID,
			WorkItemID:     wi.ID,
			WatchdogWorker: workerName,
			Instructions:   strings.TrimSpace(body.Instructions),
			Enabled:        true,
			CreatedBy:      p.ID,
		})
		if err != nil {
			return err
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: wi.WorkspaceID,
				PrincipalID: p.ID,
				Action:      "work_item.watchdog_updated",
				Command:     wi.ID + ":" + workerName,
				Outcome:     "ok",
			})
		}
		return c.JSON(fiber.Map{"watchdog": saved})
	}))

	g.Delete("/work-items/:id/watchdog", authz.RequireScope(authz.ScopeWorkItemWrite), h(func(c fiber.Ctx) error {
		p, err := wiPrincipal(c)
		if err != nil {
			return err
		}
		if p.Kind != auth.KindHuman {
			return factoryHTTPError{http.StatusForbidden, "agent_cannot_configure_watchdog"}
		}
		wi, err := lookup.Get(c.Context(), c.Params("id"))
		if err != nil {
			return wiError(err)
		}
		if !p.HasWorkspaceAccess(wi.WorkspaceID) {
			return factoryHTTPError{http.StatusNotFound, "work_item_not_found"}
		}
		err = watchdogs.DisableWatchdog(c.Context(), wi.ID, time.Now().UTC())
		if errors.Is(err, workitem.ErrWatchdogNotFound) {
			return c.JSON(fiber.Map{"ok": true, "disabled": false})
		}
		if err != nil {
			return err
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: wi.WorkspaceID,
				PrincipalID: p.ID,
				Action:      "work_item.watchdog_disabled",
				Command:     wi.ID,
				Outcome:     "ok",
			})
		}
		return c.JSON(fiber.Map{"ok": true, "disabled": true})
	}))
}
