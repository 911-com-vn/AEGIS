package gateway

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

func TestCORSDeniesUnallowedOrigin(t *testing.T) {
	app := fiber.New()
	auth.CORS(app, []string{"https://app.example.com"})
	app.Get("/x", func(c fiber.Ctx) error { return c.SendString("ok") })
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Origin", "https://evil.example.com")
	resp, _ := app.Test(req)
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "" {
		t.Errorf("expected no ACAO for evil origin, got %q", got)
	}
}

func TestCORSAllowsListedOrigin(t *testing.T) {
	app := fiber.New()
	auth.CORS(app, []string{"https://app.example.com"})
	app.Get("/x", func(c fiber.Ctx) error { return c.SendString("ok") })
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req.Header.Set("Origin", "https://app.example.com")
	resp, _ := app.Test(req)
	if got := resp.Header.Get("Access-Control-Allow-Origin"); got != "https://app.example.com" {
		t.Errorf("expected matching ACAO, got %q", got)
	}
}
