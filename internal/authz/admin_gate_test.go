package authz

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func jwtWithClaims(_ *testing.T, flags []string) string {
	payload, _ := json.Marshal(map[string]any{"flags": flags})
	return "header." + base64.RawURLEncoding.EncodeToString(payload) + ".signature"
}

func newAppWithGate() *fiber.App {
	app := fiber.New()
	app.Get("/admin/x", RequireAdminFlag, func(c fiber.Ctx) error {
		return c.SendString("ok")
	})
	return app
}

func TestAdminGateRejectsMissingToken(t *testing.T) {
	app := newAppWithGate()
	req := httptest.NewRequest("GET", "/admin/x", nil)
	resp, _ := app.Test(req)
	if resp.StatusCode != 401 {
		t.Errorf("no token: got %d want 401", resp.StatusCode)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
}

func TestAdminGateRejectsMissingFlag(t *testing.T) {
	app := newAppWithGate()
	req := httptest.NewRequest("GET", "/admin/x", nil)
	req.Header.Set("Authorization", "Bearer "+jwtWithClaims(t, []string{"agent.read"}))
	resp, _ := app.Test(req)
	if resp.StatusCode != 403 {
		t.Errorf("no flag: got %d want 403", resp.StatusCode)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
}

func TestAdminGateAllowsWithFlag(t *testing.T) {
	app := newAppWithGate()
	req := httptest.NewRequest("GET", "/admin/x", nil)
	req.Header.Set("Authorization", "Bearer "+jwtWithClaims(t, []string{"agent.admin.console"}))
	resp, _ := app.Test(req)
	if resp.StatusCode != 200 {
		t.Errorf("with flag: got %d want 200", resp.StatusCode)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
}

func TestAdminGateRejectsMalformedJWT(t *testing.T) {
	app := newAppWithGate()
	req := httptest.NewRequest("GET", "/admin/x", nil)
	req.Header.Set("Authorization", "Bearer not.a.valid.jwt.token")
	resp, _ := app.Test(req)
	if resp.StatusCode != 401 {
		t.Errorf("malformed: got %d want 401", resp.StatusCode)
	}
	_, _ = io.ReadAll(resp.Body)
	_ = resp.Body.Close()
}
