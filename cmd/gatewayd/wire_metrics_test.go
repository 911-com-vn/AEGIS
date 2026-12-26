package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/metrics"
	"github.com/gofiber/fiber/v3"
)

func TestMetricsRoute(t *testing.T) {
	metrics.Default.IncDispatch()
	get := func(token, authz string) (int, string) {
		app := fiber.New()
		registerMetricsRoute(app, token)
		req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		req.Header.Set("Authorization", authz)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	// app.Test connections come from 0.0.0.0, which is not loopback.
	if code, _ := get("", ""); code != http.StatusForbidden {
		t.Errorf("no token, remote client: %d want 403", code)
	}
	if code, _ := get("s3cret", "Bearer nope"); code != http.StatusUnauthorized {
		t.Errorf("wrong token: %d want 401", code)
	}
	code, body := get("s3cret", "Bearer s3cret")
	if code != http.StatusOK || !strings.Contains(body, "aegis_dispatch_total") || !strings.Contains(body, "go_goroutines") {
		t.Errorf("right token: %d, AEGIS or Go series missing", code)
	}
}
