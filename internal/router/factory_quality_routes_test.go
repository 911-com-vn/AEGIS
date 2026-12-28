package router

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestValidateWatcherWebhookURL_SSRFGuards(t *testing.T) {
	if err := validateWatcherWebhookURL(""); err != nil {
		t.Fatalf("empty URL should be allowed, got %v", err)
	}
	if err := validateWatcherWebhookURL("https://metrics.example.com/hook"); err != nil {
		t.Fatalf("valid HTTPS URL rejected: %v", err)
	}
	badURLs := []string{
		"http://metrics.example.com/hook",
		"https://localhost/hook",
		"https://127.0.0.1/hook",
		"https://169.254.169.254/latest/meta-data/",
		"https://10.0.0.5/internal",
		"https://service.internal/metrics",
	}
	for _, u := range badURLs {
		if err := validateWatcherWebhookURL(u); err == nil {
			t.Fatalf("expected SSRF/scheme guard to reject %q", u)
		}
	}
}

func TestFactoryQualityRoutes_BlocksAgentOnGovernanceMutations(t *testing.T) {
	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		kind := auth.KindHuman
		if c.Get("X-Test-Kind") == "agent" {
			kind = auth.KindAgent
		}
		p := auth.Principal{
			ID:         "p_test",
			Kind:       kind,
			Flags:      []string{authz.AdminFlag},
			Workspaces: []string{"ws_default"},
		}
		c.Locals("auth.principal", p)
		return c.Next()
	})
	// Non-nil zero pgxpool.Pool suffices for authz/validation gates evaluated before any DB query.
	RegisterFactoryQualityRoutes(app.Group("/api/v1"), &pgxpool.Pool{}, nil)

	agentMutatingRoutes := []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodPost, "/api/v1/workspaces/ws_default/factories/default/pr-cards", `{}`},
		{http.MethodPut, "/api/v1/workspaces/ws_default/factories/default/scoreboard/settings", `{}`},
		{http.MethodPost, "/api/v1/workspaces/ws_default/factories/default/model-races", `{}`},
		{http.MethodPut, "/api/v1/workspaces/ws_default/factories/default/watcher-policy", `{"autonomy_level":"act","kill_switch_enabled":false}`},
		{http.MethodPost, "/api/v1/workspaces/ws_default/factories/default/watches", `{}`},
		{http.MethodPost, "/api/v1/workspaces/ws_default/watches/pmw_1/sample", `{}`},
		{http.MethodPost, "/api/v1/workspaces/ws_default/watches/pmw_1/feedback", `{"agreed":true}`},
		{http.MethodPost, "/api/v1/workspaces/ws_default/watches/pmw_1/trigger-undo", `{}`},
	}

	for _, tc := range agentMutatingRoutes {
		req := httptest.NewRequest(tc.method, tc.path, bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Test-Kind", "agent")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s %s: %v", tc.method, tc.path, err)
		}
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 Forbidden for KindAgent on %s %s, got %d", tc.method, tc.path, resp.StatusCode)
		}
	}

	// Verify human admin SSRF rejection on PUT /watcher-policy returns 400 before touching DB.
	ssrfReq := httptest.NewRequest(http.MethodPut, "/api/v1/workspaces/ws_default/factories/default/watcher-policy",
		bytes.NewBufferString(`{"autonomy_level":"watch","watch_window_hours":24,"poll_interval_minutes":10,"metrics_webhook_url":"http://127.0.0.1:9000/hook"}`))
	ssrfReq.Header.Set("Content-Type", "application/json")
	ssrfResp, err := app.Test(ssrfReq)
	if err != nil {
		t.Fatalf("ssrf req: %v", err)
	}
	if ssrfResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for SSRF webhook URL, got %d", ssrfResp.StatusCode)
	}

	// Verify WatchWindowHours > 168 returns 400 instead of 500 DB CHECK error.
	boundsReq := httptest.NewRequest(http.MethodPut, "/api/v1/workspaces/ws_default/factories/default/watcher-policy",
		bytes.NewBufferString(`{"autonomy_level":"watch","watch_window_hours":999,"poll_interval_minutes":10}`))
	boundsReq.Header.Set("Content-Type", "application/json")
	boundsResp, err := app.Test(boundsReq)
	if err != nil {
		t.Fatalf("bounds req: %v", err)
	}
	if boundsResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 Bad Request for watch_window_hours=999, got %d", boundsResp.StatusCode)
	}
}
