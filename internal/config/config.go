// Package config loads Gateway config from env vars.
package config

import (
	"os"
	"strconv"
	"time"
)

// Config holds all runtime configuration for the Gateway.
type Config struct {
	HTTPAddr        string        // listen address, e.g. ":8443"
	NATSURL         string        // NATS connection URL
	RedisAddr       string        // Asynq Redis address
	WorkspaceMount  string        // bind mount for node daemon volumes
	ShutdownTimeout time.Duration // graceful shutdown budget
	HealthOnly      bool          // test flag: only register /healthz (no business routes)

	// TLS: when both files are set, the gateway serves HTTPS with a
	// GetCertificate callback backed by tls.CertLoader. When either is
	// empty, the gateway falls back to plain HTTP (dev mode). See
	// cmd/gatewayd/main.go.
	TLSCertFile string
	TLSKeyFile  string
	// TLSClientCAFile is the CA that signs node certificates. When set, a node
	// tunnel needs one, issued for its node ID, on top of the node token.
	TLSClientCAFile string
	// TLSClientCRLFile lists revoked node certificates. Needs TLSClientCAFile.
	TLSClientCRLFile string
}

// FromEnv builds a Config from environment variables with sensible defaults.
func FromEnv() Config {
	return Config{
		HTTPAddr:        envOr("AEGIS_GATEWAY_HTTP_ADDR", ":8443"),
		NATSURL:         envOr("AEGIS_NATS_URL", "nats://localhost:4222"),
		RedisAddr:       envOr("AEGIS_REDIS_ADDR", "localhost:6379"),
		WorkspaceMount:  envOr("AEGIS_WORKSPACE_MOUNT", "/var/data/workspaces:/app/workspaces"),
		ShutdownTimeout: envDuration("AEGIS_SHUTDOWN_TIMEOUT", 15*time.Second),
		TLSCertFile:     os.Getenv("AEGIS_TLS_CERT_FILE"),
		TLSKeyFile:      os.Getenv("AEGIS_TLS_KEY_FILE"),
		TLSClientCAFile: os.Getenv("AEGIS_TLS_CLIENT_CA_FILE"),
		TLSClientCRLFile: os.Getenv("AEGIS_TLS_CLIENT_CRL_FILE"),
	}
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envDuration(k string, def time.Duration) time.Duration {
	if v := os.Getenv(k); v != "" {
		if secs, err := strconv.Atoi(v); err == nil {
			return time.Duration(secs) * time.Second
		}
	}
	return def
}
