// Package main is the AEGIS Gateway binary entrypoint (per F2 plan Task 1 Step 5).
// This thin wrapper exists because cmd/gateway/ is package gateway (required for
// testability) and Go forbids importing package main across compilation units.
//
// F3 adds mTLS wiring: when AEGIS_TLS_CERT_FILE and AEGIS_TLS_KEY_FILE are set,
// the gateway serves HTTPS with a tls.CertLoader-backed GetCertificate callback
// (periodic refresh via internal/tls). When unset, the gateway falls back to
// plain HTTP (dev mode).
package main

import (
	"context"
	"crypto/tls"
	"log"
	"os/signal"
	"syscall"

	"github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/config"
	tlspkg "github.com/aegis/aegis/internal/tls"
	"github.com/gofiber/fiber/v3"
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

	// Build the ListenConfig. When mTLS is configured, install a
	// GetCertificate callback that delegates to the live CertLoader snapshot,
	// so cert rotation takes effect without restarting the listener. The
	// listener itself is created once and serves whichever cert is current.
	listenCfg := fiber.ListenConfig{DisableStartupMessage: true}
	var certLoader *tlspkg.CertLoader
	if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
		loader, err := tlspkg.NewCertLoader(cfg.TLSCertFile, cfg.TLSKeyFile, tlspkg.RefreshInterval)
		if err != nil {
			log.Fatalf("aegis-gateway: TLS init: %v", err)
		}
		certLoader = loader
		listenCfg.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			GetCertificate: func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
				snap, err := loader.Snapshot()
				if err != nil {
					return nil, err
				}
				return &snap.Cert, nil
			},
		}
		log.Printf("aegis-gateway: mTLS enabled cert=%s key=%s", cfg.TLSCertFile, cfg.TLSKeyFile)
	} else {
		log.Printf("aegis-gateway: TLS not configured (AEGIS_TLS_CERT_FILE / AEGIS_TLS_KEY_FILE unset); serving plain HTTP — dev mode only")
	}

	// Graceful shutdown on SIGINT/SIGTERM. Stops the CertLoader refresh loop
	// after the listener exits.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	if certLoader != nil {
		defer func() { _ = certLoader.Close() }()
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("aegis-gateway listening on %s (NATS=%s, Redis=%s)", cfg.HTTPAddr, cfg.NATSURL, cfg.RedisAddr)
		errCh <- app.Listen(cfg.HTTPAddr, listenCfg)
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
