package router

import (
	"context"
	"log"
	"net/http"
	"strings"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// EngineQuotaStore is workitem.PostgresQuota.
type EngineQuotaStore interface {
	Outages(ctx context.Context, workspaceID string) ([]workitem.EngineOutage, error)
	Clear(ctx context.Context, workspaceID, engine string) (bool, error)
}

// RegisterEngineQuotaRoutes shows which engines are out of quota in the
// workspace of a factory, and lets an administrator say that one is back.
func RegisterEngineQuotaRoutes(api fiber.Router, factories FactoryStore, store EngineQuotaStore, ledger audit.Ledger) {
	if api == nil || factories == nil || store == nil {
		return
	}
	api.Get("/factories/:id/engine-quota", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		f, err := factories.GetFactory(c.Context(), strings.Clone(c.Params("id")))
		if err != nil || (!authz.HasAdminFlag(p) && !p.HasWorkspaceAccess(f.WorkspaceID)) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		items, err := store.Outages(c.Context(), f.WorkspaceID)
		if err != nil {
			log.Printf("router: engine_quota: %v", err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		return c.JSON(fiber.Map{"items": items})
	})

	api.Delete("/factories/:id/engine-quota/:engine", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		f, err := factories.GetFactory(c.Context(), strings.Clone(c.Params("id")))
		if err != nil || (!authz.HasAdminFlag(p) && !p.HasWorkspaceAccess(f.WorkspaceID)) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		if p.Kind != auth.KindHuman || !authz.HasAdminFlag(p) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "admin_required"})
		}
		engine := strings.Clone(c.Params("engine"))
		cleared, err := store.Clear(c.Context(), f.WorkspaceID, engine)
		if err != nil {
			log.Printf("router: clear_engine_quota: %v", err)
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "internal_error"})
		}
		if !cleared {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "engine_not_out"})
		}
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				WorkspaceID: f.WorkspaceID, TaskID: "fac:" + f.ID, PrincipalID: p.ID,
				Action: "factory.engine_quota.cleared", Outcome: "ok", Command: "engine=" + engine,
			})
		}
		return c.JSON(fiber.Map{"engine": engine, "cleared": true})
	})
}
