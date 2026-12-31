package router

import (
	"context"
	"net/http"

	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

// RegisterAnomalyRoutes mounts GET /api/v1/system/anomalies (admin-only,
// Cache-Control: no-store) for live fleet self-protection alerts (WS5).
func RegisterAnomalyRoutes(api fiber.Router, eval func(ctx context.Context) cluster.AnomalyReport) {
	if api == nil || eval == nil {
		return
	}
	api.Get("/system/anomalies", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		c.Set("Cache-Control", "no-store")
		rep := eval(c.Context())
		return c.Status(http.StatusOK).JSON(rep)
	})
}
