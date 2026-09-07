// Package main is the AEGIS Gateway binary entrypoint (per F2 plan Task 1 Step 5).
// This thin wrapper exists because cmd/gateway/ is package gateway (required for
// testability) and Go forbids importing package main across compilation units.
package main

import (
	"context"
	"log"
	"os/signal"
	"syscall"

	"github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/config"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

func main() {
	cfg := config.FromEnv()

	app := gateway.NewApp(gateway.Config{
		HTTPAddr:        cfg.HTTPAddr,
		NATSURL:         cfg.NATSURL,
		RedisAddr:       cfg.RedisAddr,
		WorkspaceMount:  cfg.WorkspaceMount,
		ShutdownTimeout: cfg.ShutdownTimeout,
	})

	// Expose Prometheus /metrics using the default registry. The endpoint is
	// anonymous per common convention; F3 can make it conditional on the
	// scraper's source range.
	app.Get("/metrics", adaptor.HTTPHandler(promhttp.Handler()))

	// Graceful shutdown on SIGINT/SIGTERM.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		log.Printf("aegis-gateway listening on %s (NATS=%s, Redis=%s)", cfg.HTTPAddr, cfg.NATSURL, cfg.RedisAddr)
		errCh <- app.Listen(cfg.HTTPAddr)
	}()

	select {
	case <-ctx.Done():
		log.Print("aegis-gateway: shutdown signal received")
	case err := <-errCh:
		if err != nil {
			log.Fatalf("aegis-gateway: listen error: %v", err)
		}
	}

	if err := app.Shutdown(); err != nil {
		log.Printf("aegis-gateway: shutdown error: %v", err)
	}
}
