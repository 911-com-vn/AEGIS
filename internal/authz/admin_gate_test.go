package authz

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// P0-C2 fix: the prior test passed an UNSIGNED base64url-encoded
// JSON token and asserted 200 — that's exactly the forge-to-admin
// hole we just closed. The new test mounts auth.RequireBearerHandler
// first (so principal is verified via HMAC) then RequireAdminFlag
// (which reads the verified principal's Flags).
func newAppWithAuthAndGate(t *testing.T) (*fiber.App, *auth.MockProvider) {
	t.Helper()
	idp := auth.NewMockProvider(
		[]byte("test-secret-key-32-bytes-long!!"),
		"test-issuer",
		"aegis-test",
	)
	app := fiber.New()
	app.Get("/admin/x",
		auth.RequireBearerHandler(idp),
		RequireAdminFlag,
		func(c fiber.Ctx) error {
			return c.SendString("ok")
		},
	)
	return app, idp
}

func newAppWithGateOnly() *fiber.App {
	// Used to assert the gate alone (no auth middleware) returns 401.
	app := fiber.New()
	app.Get("/admin/x", RequireAdminFlag, func(c fiber.Ctx) error {
		return c.SendString("ok")
	})
	return app
}

func jwtWithClaims(flags []string) string {
	// Helper: hand-build a base64url JSON token. Used to assert the
	// gate REJECTS unsigned tokens (P0-C2 forge-to-admin).
	return "header." + base64url(flags) + ".signature"
}

func base64url(v any) string {
	b, _ := json.Marshal(v)
	return base64.RawURLEncoding.EncodeToString(b)
}

func TestAdminGateRejectsMissingToken(t *testing.T) {
	app, _ := newAppWithAuthAndGate(t)
	req := httptest.NewRequest("GET", "/admin/x", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("no token: got %d want 401", resp.StatusCode)
	}
}

func TestAdminGateRejectsUnsignedToken(t *testing.T) {
	// P0-C2: an unsigned token claiming agent.admin.console MUST be
	// rejected at 401 (auth middleware fails signature verification).
	app, _ := newAppWithAuthAndGate(t)
	req := httptest.NewRequest("GET", "/admin/x", nil)
	req.Header.Set("Authorization", "Bearer "+jwtWithClaims([]string{AdminFlag}))
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("unsigned token: got %d want 401", resp.StatusCode)
	}
}

func TestAdminGateRejectsValidTokenMissingFlag(t *testing.T) {
	app, idp := newAppWithAuthAndGate(t)
	tok, _ := idp.Issue(auth.Principal{
		ID:         "usr_alice",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_x"},
	})
	req := httptest.NewRequest("GET", "/admin/x", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Errorf("no flag: got %d want 403", resp.StatusCode)
	}
}

func TestAdminGateAllowsWithVerifiedFlag(t *testing.T) {
	app, idp := newAppWithAuthAndGate(t)
	tok, _ := idp.IssueWithFlags(auth.Principal{
		ID:         "usr_alice",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_x"},
	}, []string{AdminFlag})
	req := httptest.NewRequest("GET", "/admin/x", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		bb, _ := io.ReadAll(resp.Body)
		t.Errorf("with flag: got %d want 200 (body=%s)", resp.StatusCode, string(bb))
	}
}

func TestAdminGateWithoutAuthMiddlewareIs401(t *testing.T) {
	// Defensive: if the gate is mounted without auth.RequireBearer
	// first, no principal is on ctx → the gate returns 401 (not 200).
	app := newAppWithGateOnly()
	req := httptest.NewRequest("GET", "/admin/x", nil)
	req.Header.Set("Authorization", "Bearer "+jwtWithClaims([]string{AdminFlag}))
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("gate without auth: got %d want 401 (forged token should NOT pass)", resp.StatusCode)
	}
}

func TestAdminGateRejectsExpiredToken(t *testing.T) {
	app, idp := newAppWithAuthAndGate(t)
	expired := time.Now().Add(-time.Hour)
	tok, _ := idp.IssueWithFlags(auth.Principal{
		ID:         "usr_alice",
		Kind:       auth.KindHuman,
		Workspaces: []string{"ws_x"},
		ExpiresAt:  expired,
	}, []string{AdminFlag})
	req := httptest.NewRequest("GET", "/admin/x", nil)
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, _ := app.Test(req)
	defer resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("expired: got %d want 401", resp.StatusCode)
	}
}
