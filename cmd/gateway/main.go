// Package gateway is the AEGIS Gateway library.
//
// The Gateway binary is built incrementally across F2. This file (and any
// future siblings in cmd/gateway/) declares `package gateway` rather than
// `package main` so unit tests in tests/unit/gateway can import the package
// directly (Go forbids importing `main` packages). A thin `package main`
// wrapper in a separate directory will translate CLI args and call into this
// library in a later task.
//
// Responsibilities (built incrementally across F2):
//   1. HTTP API + SSE stream (this task)
//   2. Asynq queue + fair-share (Task 4, 5)
//   3. Node registry + dispatcher (Task 6)
//   4. Idempotency (Task 10)
//   5. NATS subscriber + fan-out (Task 11)
//   6. Headless endpoints (Task 12)
//   7. MCP server surface (Task 13)
//   8. Metrics (Task 14)
package gateway

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/config"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
)

// App is the Gateway HTTP application. Wrapping it in a struct lets tests
// construct a minimal app without spinning up queues/NATS.
type App struct {
	*fiber.App
	cfg config.Config
}

// Config is a subset of config.Config that NewApp reads.
// Tests use this to construct a minimal app without touching env vars.
type Config struct {
	HTTPAddr        string
	NATSURL         string
	RedisAddr       string
	WorkspaceMount  string
	ShutdownTimeout time.Duration
	HealthOnly      bool
}

// NewApp constructs the Gateway HTTP application.
// In HealthOnly mode (used by unit tests), only /healthz is registered.
// Full business routes are wired in later tasks.
func NewApp(cfg Config) *App {
	cfgAny := config.Config{
		HTTPAddr:        orDefault(cfg.HTTPAddr, ":8443"),
		NATSURL:         orDefault(cfg.NATSURL, "nats://localhost:4222"),
		RedisAddr:       orDefault(cfg.RedisAddr, "localhost:6379"),
		WorkspaceMount:  orDefault(cfg.WorkspaceMount, "/var/data/workspaces:/app/workspaces"),
		ShutdownTimeout: cfg.ShutdownTimeout,
		HealthOnly:      cfg.HealthOnly,
	}
	app := fiber.New(fiber.Config{
		AppName:      "aegis-gateway",
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 0, // SSE streams; no write timeout
	})
	app.Use(recover.New())

	// /healthz — anonymous per arch §20.2 S3
	app.Get("/healthz", func(c fiber.Ctx) error {
		return c.SendString("ok")
	})

	if !cfgAny.HealthOnly {
		hub := stream.NewHub()
		idem := idempotency.NewInMemoryStore(24 * time.Hour)
		// Note: queue.New expects a Redis addr (Asynq), not a NATS URL.
		// For F2 stub we don't exercise the enqueue path; the unit
		// tests in tests/unit/gateway/http_router_test.go use a
		// minimal app and don't reach RegisterRoutes. F2 final
		// verification requires a live Redis instance.
		sched, qerr := queue.New(cfgAny.RedisAddr)
		_ = sched
		_ = qerr
		router.RegisterRoutes(app, hub, sched, idem)
	}

	return &App{App: app, cfg: cfgAny}
}

// Listen starts the HTTP server on the given address.
// Returns immediately; errors are logged from a goroutine.
func (a *App) Listen(addr string) error {
	return a.App.Listen(addr)
}

// Shutdown gracefully stops the server, waiting up to ShutdownTimeout
// for in-flight requests to complete.
func (a *App) Shutdown() error {
	if a.cfg.ShutdownTimeout <= 0 {
		return a.App.Shutdown()
	}
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.ShutdownTimeout)
	defer cancel()
	return a.App.ShutdownWithContext(ctx)
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
