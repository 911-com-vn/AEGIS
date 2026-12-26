package main

import (
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// registerSnapshotGCRoute mounts POST /api/v1/factories/snapshots/gc (admin-only).
func registerSnapshotGCRoute(app *fiber.App, idp auth.IdentityProvider, pool *pgxpool.Pool) {
	if app == nil || pool == nil {
		return
	}
	store := definition.NewPostgresStore(pool)
	app.Post("/api/v1/factories/snapshots/gc", auth.RequireBearerHandler(idp), authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body struct {
			KeepPerFactory int   `json:"keep_per_factory"`
			OlderThanDays  int   `json:"older_than_days"`
			DryRun         *bool `json:"dry_run"`
		}
		_ = c.Bind().Body(&body)
		if body.KeepPerFactory <= 0 {
			body.KeepPerFactory = 10
		}
		if body.OlderThanDays <= 0 {
			body.OlderThanDays = 30
		}
		dryRun := true
		if body.DryRun != nil {
			dryRun = *body.DryRun
		}
		res, err := store.PruneSnapshots(c.Context(), body.KeepPerFactory, time.Duration(body.OlderThanDays)*24*time.Hour, dryRun)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "snapshot_gc_failed", "detail": err.Error()})
		}
		return c.JSON(res)
	})
}
