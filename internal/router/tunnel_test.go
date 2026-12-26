package router

import (
	"testing"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

func TestTunnelRouteRegistered(t *testing.T) {
	reg := cluster.NewRegistry()
	app := fiber.New()
	RegisterTunnelRoute(app, reg, "", false, nil)

	found := false
	for _, routes := range app.Stack() {
		for _, r := range routes {
			if r.Path == "/aegis/v1/tunnel" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("tunnel route not found in app stack")
	}
}
