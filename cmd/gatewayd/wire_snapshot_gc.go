package main

import (
	"log"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerSnapshotGCRoute mounts POST /api/v1/factories/snapshots/gc (admin-only).
// It reports the unused snapshots; asking it to delete them is refused.
func registerSnapshotGCRoute(app *fiber.App, idp auth.IdentityProvider, pool *pgxpool.Pool) {
	if app == nil || pool == nil {
		return
	}
	registerSnapshotGCRouteOnRouter(app.Group("/api/v1", auth.RequireBearerHandler(idp)), pool)
}

func registerSnapshotGCRouteOnRouter(api fiber.Router, pool *pgxpool.Pool) {
	if api == nil || pool == nil {
		return
	}
	store := definition.NewPostgresStore(pool)
	api.Post("/factories/snapshots/gc", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body struct {
			KeepPerFactory int   `json:"keep_per_factory"`
			OlderThanDays  int   `json:"older_than_days"`
			DryRun         *bool `json:"dry_run"`
		}
		if len(c.Body()) > 0 {
			if err := c.Bind().Body(&body); err != nil {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid_body"})
			}
		}
		if body.DryRun != nil && !*body.DryRun {
			return c.Status(fiber.StatusConflict).JSON(fiber.Map{
				"error":   "snapshots_immutable",
				"message": "definition snapshots cannot be deleted; call this with dry_run=true to list the unused ones",
			})
		}
		if body.KeepPerFactory <= 0 {
			body.KeepPerFactory = 10
		}
		if body.OlderThanDays <= 0 {
			body.OlderThanDays = 30
		}
		candidates, err := store.PlanSnapshotGC(c.Context(), body.KeepPerFactory, time.Duration(body.OlderThanDays)*24*time.Hour)
		if err != nil {
			log.Printf("gatewayd: %v", err)
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "snapshot_gc_failed"})
		}
		return c.JSON(fiber.Map{
			"keep_per_factory": body.KeepPerFactory, "older_than_days": body.OlderThanDays,
			"dry_run": true, "candidates": candidates,
		})
	})
}
