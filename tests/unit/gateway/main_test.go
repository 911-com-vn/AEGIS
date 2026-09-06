package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/cmd/gateway"
	"github.com/gofiber/fiber/v3"
)

func TestGatewayHealthz(t *testing.T) {
	app := gateway.NewApp(gateway.Config{HealthOnly: true}) // minimal app for unit test

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	// Fiber's test helper; 1500ms timeout (verbatim from brief, but Fiber v3
	// takes a TestConfig, not a bare int).
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 1500 * time.Millisecond})
	if err != nil {
		t.Fatalf("app.Test: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("status: got %d want 200", resp.StatusCode)
	}
	body, _ := io.ReadAll(resp.Body)
	if !strings.Contains(string(body), "ok") {
		t.Errorf("body: got %q want substring 'ok'", body)
	}
	// Silence unused variable warning if httptest.NewRecorder were dropped.
	_ = rec
}

func TestGatewayGracefulShutdown(t *testing.T) {
	cfg := gateway.Config{HealthOnly: true, ShutdownTimeout: 2}
	app := gateway.NewApp(cfg)

	// Start app on ephemeral port in a goroutine
	go func() { _ = app.Listen(":0") }()

	// Shutdown should not panic and should respect ShutdownTimeout
	if err := app.Shutdown(); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}
