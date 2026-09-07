package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

func newAuthApp(allowlist []string) (*fiber.App, *auth.MockProvider) {
	mp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	app := fiber.New()
	auth.RequireBearer(app, mp, allowlist)
	app.Get("/workspaces/:ws_id/data", func(c fiber.Ctx) error {
		ws := c.Params("ws_id")
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(fiber.StatusUnauthorized).SendString(`{"error":"no principal"}`)
		}
		if !p.HasWorkspaceAccess(ws) {
			return c.Status(fiber.StatusForbidden).SendString(`{"error":"no access"}`)
		}
		return c.SendString("ok")
	})
	return app, mp
}

func TestAuthMiddlewareRejectsNoHeader(t *testing.T) {
	app, _ := newAuthApp(nil)
	req := httptest.NewRequest(http.MethodGet, "/workspaces/ws_a/data", nil)
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("got %d want 401", resp.StatusCode)
	}
}

func TestAuthMiddlewareAcceptsValidToken(t *testing.T) {
	app, mp := newAuthApp(nil)
	p := auth.Principal{ID: "usr_x", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}}
	tok, _ := mp.Issue(p)
	req := httptest.NewRequest(http.MethodGet, "/workspaces/ws_a/data", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Errorf("got %d want 200, body %s", resp.StatusCode, body)
	}
}

func TestRBACRejectsCrossWorkspace(t *testing.T) {
	app, mp := newAuthApp(nil)
	p := auth.Principal{ID: "usr_y", Kind: auth.KindHuman, Workspaces: []string{"ws_b"}}
	tok, _ := mp.Issue(p)
	req := httptest.NewRequest(http.MethodGet, "/workspaces/ws_a/data", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("got %d want 403", resp.StatusCode)
	}
}

func TestAuthMiddlewareRejectsInvalidToken(t *testing.T) {
	app, _ := newAuthApp(nil)
	req := httptest.NewRequest(http.MethodGet, "/workspaces/ws_a/data", nil)
	req.Header.Set("Authorization", "Bearer not-a-real-token")
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("got %d want 401", resp.StatusCode)
	}
}
