// tests/authz/anonymous_blocked_test.go — P0-C1 regression guard
//
// Per arch §F3.2, every /api/v1/* run/task/event endpoint MUST require
// a valid bearer token AND emit an audit row. Prior to P0-C1 the auth
// + audit middlewares were registered AFTER the routes in
// internal/router/http_router.go, so Fiber v3 skipped them — every
// /api/v1 endpoint was reachable anonymously and unaudited.
//
// This file asserts that anonymous requests to each /api/v1/* path
// return 401 (C1 fix) — independent of the routing middlewares
// accidentally working via the test setup.
package authz

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
)

func newAnonymouslyBlockedApp(t *testing.T) *fiber.App {
	t.Helper()
	hub := stream.NewHub()
	idem := idempotency.NewInMemoryStore(24 * time.Hour)
	idp := auth.NewMockProvider(
		[]byte("test-secret-key-32-bytes-long!!"),
		"test-issuer",
		"aegis-test",
	)
	app := fiber.New()
	router.RegisterRoutes(app, router.NewAPIGroup(app, idp, audit.NoopLedger{}), hub, nil, idem, idp, audit.NoopLedger{}, nil, knowledge.Noop{}, nil, nil, nil)
	return app
}

// Each path is exercised anonymously; the auth.RequireBearer middleware
// (now installed BEFORE the routes — see internal/router/http_router.go
// after the P0-C1 fix) MUST return 401.
func TestAnonymousRequestsAreRejected(t *testing.T) {
	app := newAnonymouslyBlockedApp(t)
	cases := []struct {
		method string
		path   string
		body   []byte
	}{
		{method: "POST", path: "/api/v1/runs", body: []byte(`{"prompt":"hi"}`)},
		{method: "GET", path: "/api/v1/runs/run_abc", body: nil},
		{method: "POST", path: "/api/v1/runs/run_abc/await", body: nil},
		{method: "POST", path: "/api/v1/runs/run_abc/interrupt", body: nil},
		{method: "GET", path: "/api/v1/runs/run_abc/events", body: nil},
		{method: "GET", path: "/api/v1/tasks/task_1", body: nil},
		{method: "POST", path: "/api/v1/tasks/task_1/cancel", body: nil},
	}
	for _, tc := range cases {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			var req *http.Request
			if len(tc.body) > 0 {
				req = httptest.NewRequest(tc.method, tc.path, bytes.NewReader(tc.body))
			} else {
				req = httptest.NewRequest(tc.method, tc.path, nil)
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("app.Test: %v", err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusUnauthorized {
				bb, _ := io.ReadAll(resp.Body)
				t.Errorf("anonymous %s %s: got %d, want 401 (body=%s)", tc.method, tc.path, resp.StatusCode, string(bb))
			}
		})
	}
}

