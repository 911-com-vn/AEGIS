package router

import (
	"context"
	"net/http"

	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

// RegisterBurstRoutes mounts admin-only cloud burst inspection and emergency
// drain endpoints:
//
//	GET  /api/v1/system/burst       (no-store)
//	POST /api/v1/system/burst/drain (destroys all active cloud burst machines)
func RegisterBurstRoutes(api fiber.Router, ctrl *cluster.BurstController) {
	if api == nil {
		return
	}
	api.Get("/system/burst", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		if ctrl == nil {
			return c.Status(http.StatusOK).JSON(cluster.BurstStatus{
				Enabled:   false,
				Provider:  "none",
				Instances: []cluster.BurstInstance{},
			})
		}
		return c.Status(http.StatusOK).JSON(ctrl.Snapshot(c.Context()))
	})

	api.Post("/system/burst/drain", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if ctrl == nil || !ctrl.Enabled() {
			return c.Status(http.StatusOK).JSON(fiber.Map{"ok": true, "destroyed": 0})
		}
		n, err := ctrl.DrainAll(c.Context())
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"ok": false, "destroyed": n, "error": err.Error()})
		}
		return c.Status(http.StatusOK).JSON(fiber.Map{"ok": true, "destroyed": n})
	})
}

// burstSnapshotProvider avoids nil-check clutter in callers.
var _ = context.Background
