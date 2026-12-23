// Package router - F17 GET /api/v1/workers (design §9.1).
// Read-only effective worker view from a pinned F15 definition snapshot.
package router

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/gofiber/fiber/v3"
)

type workerFactoryStore interface {
	GetFactory(ctx context.Context, id string) (definition.Factory, error)
	Snapshot(ctx context.Context, fdefID string) (definition.Snapshot, error)
}

// RegisterWorkerRoutes mounts GET /api/v1/workers behind auth + audit (R1).
func RegisterWorkerRoutes(app *fiber.App, idp auth.IdentityProvider, ledger audit.Ledger, store workerFactoryStore) {
	if app == nil || idp == nil || store == nil {
		return
	}
	g := app.Group("/api/v1", auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger), factoryAuditWorkspace)
	g.Get("/workers", factoryHandler(func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return factoryHTTPError{http.StatusUnauthorized, "unauthorized"}
		}
		factoryID := strings.TrimSpace(c.Query("factory_id"))
		if factoryID == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "E_FACTORY_ID_REQUIRED", "message": "factory_id is required"})
		}
		fac, err := store.GetFactory(c.Context(), factoryID)
		if err != nil || !p.HasWorkspaceAccess(fac.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "E_FACTORY_NOT_FOUND", "message": "factory not found"})
		}
		c.Locals("audit.workspace_id", fac.WorkspaceID)
		defID := strings.TrimSpace(c.Query("definition_id"))
		if defID == "" {
			defID = fac.DefinitionID
		}
		if defID == "" {
			return c.JSON(fiber.Map{"factory_id": fac.ID, "definition_id": "", "items": []any{}, "next_cursor": nil})
		}
		snap, err := store.Snapshot(c.Context(), defID)
		if err != nil || snap.FactoryID != fac.ID {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "E_DEFINITION_NOT_FOUND", "message": "definition not found"})
		}
		_, _, workers, err := worker.LoadConfigLayers(snap)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "E_STORE", "message": err.Error()})
		}
		names := make([]string, 0, len(workers))
		for name := range workers {
			names = append(names, name)
		}
		sort.Strings(names)
		if cur := c.Query("cursor"); cur != "" {
			kept := names[:0]
			for _, n := range names {
				if n > cur {
					kept = append(kept, n)
				}
			}
			names = kept
		}
		limit := 100
		if raw := c.Query("limit"); raw != "" {
			if n, serr := strconv.Atoi(raw); serr == nil && n > 0 {
				limit = n
			}
			if limit > 200 {
				limit = 200
			}
		}
		role := strings.TrimSpace(c.Query("role"))
		q := strings.ToLower(strings.TrimSpace(c.Query("q")))
		items := make([]fiber.Map, 0, limit)
		for _, name := range names {
			if len(items) >= limit {
				break
			}
			rw := workers[name]
			eff := rw.Effective
			if role != "" && eff.WorkerRole != role {
				continue
			}
			if q != "" && !strings.Contains(strings.ToLower(name), q) && !strings.Contains(strings.ToLower(eff.Description), q) {
				continue
			}
			visible, _, serr := worker.DiscoverSkills(snap, name, "", "", "")
			if serr != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "E_STORE", "message": serr.Error()})
			}
			skills := make([]fiber.Map, 0, len(visible))
			for _, sk := range visible {
				skills = append(skills, fiber.Map{"name": sk.Name, "scope": sk.Scope, "sha256": sk.SHA256})
			}
			var budget any
			if eff.BudgetMaxUsd > 0 {
				budget = fiber.Map{"maxUsdPerTask": eff.BudgetMaxUsd}
			}
			items = append(items, fiber.Map{
				"name": name, "workerRole": eff.WorkerRole, "description": eff.Description,
				"engine": eff.Engine, "model": eff.Model, "router": eff.Router,
				"reasoningLevel": eff.ReasoningLevel, "profile": eff.Profile,
				"taskClass": eff.TaskClass, "runner": eff.Runner, "runnerLabels": eff.RunnerLabels,
				"isolation": orDef(eff.Isolation, worker.IsolationContainer),
				"budget":    budget, "skills": skills, "mcpServers": eff.MCPServers,
				"source": fiber.Map{"path": "workers/" + name + "/worker.md", "sha256": rw.SourceSHA256},
			})
		}
		resp := fiber.Map{"factory_id": fac.ID, "definition_id": snap.ID, "items": items, "next_cursor": nil}
		if len(items) == limit && len(names) > len(items) {
			resp["next_cursor"] = items[len(items)-1]["name"]
		}
		return c.JSON(resp)
	}))
}

func orDef(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
