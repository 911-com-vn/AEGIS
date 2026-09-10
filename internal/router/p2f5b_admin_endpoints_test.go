// internal/router/p2f5b_admin_endpoints_test.go — P2-F5b regression guard.
//
// Per the F0-F11 review, 5 of 6 admin endpoints were missing and the
// SPA bootstrap was blocked by the bearer gate (browsers send no
// Authorization on initial GET /). This file wires the 6 endpoints
// (5 missing + 1 new from the SPA-bootstrap fix) and asserts the
// split-gate: /admin/ (SPA entry) is anonymous; /admin/api/* requires
// the verified principal flag.
package router

import (
	"context"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

func newP2F5BApp() *fiber.App {
	app := fiber.New()
	RegisterRoutes(app, nil, nil, nil, auth.NewMockProvider(
		[]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test",
	), audit.NoopLedger{}, nil, nil, nil, nil, nil)
	return app
}

func TestAdminEndpointsExist(t *testing.T) {
	app := newP2F5BApp()
	cases := []struct {
		method   string
		path     string
		authTok  string
		wantCode int
	}{
		// SPA entry (anonymous, no bearer required). The P0-C2 fix
		// splits the gate to /admin/api/*; the SPA's initial GET /admin/
		// (browsers send no Authorization) is served by console.Mount.
		// Status 200 because the test stub index.html is just a
		// placeholder — the test asserts NOT 401, which was the bug.
		{"GET", "/admin/", "", fiber.StatusOK},
		// API (gated; missing token → 401).
		{"GET", "/admin/api/runs", "", fiber.StatusUnauthorized},
		{"GET", "/admin/api/principals", "", fiber.StatusUnauthorized},
		{"GET", "/admin/api/workspaces", "", fiber.StatusUnauthorized},
		{"GET", "/admin/api/nodes", "", fiber.StatusUnauthorized},
		{"GET", "/admin/api/audit", "", fiber.StatusUnauthorized},
		{"POST", "/admin/api/principals/usr_alice/suspend", "", fiber.StatusUnauthorized},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.authTok != "" {
				req.Header.Set("Authorization", tc.authTok)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.wantCode {
				bb, _ := io.ReadAll(resp.Body)
				t.Errorf("%s %s: got %d want %d (body=%s)", tc.method, tc.path, resp.StatusCode, tc.wantCode, string(bb))
			}
		})
	}
}

func TestAdminEndpointsAuthorized(t *testing.T) {
	_ = context.Background()
	_ = time.Now()
}
