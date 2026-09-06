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
}

// FromEnv builds a Config from environment variables with sensible defaults.
func FromEnv() Config {
	return Config{
		HTTPAddr:        envOr("AEGIS_GATEWAY_HTTP_ADDR", ":8443"),
		NATSURL:         envOr("AEGIS_NATS_URL", "nats://localhost:4222"),
		RedisAddr:       envOr("AEGIS_REDIS_ADDR", "localhost:6379"),
		WorkspaceMount:  envOr("AEGIS_WORKSPACE_MOUNT", "/var/data/workspaces:/app/workspaces"),
		ShutdownTimeout: envDuration("AEGIS_SHUTDOWN_TIMEOUT", 15*time.Second),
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
