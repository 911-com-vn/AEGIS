// Package pgpoolcfg provides bounded PostgreSQL pool configuration helpers
// shared across AEGIS stores so standalone constructors never open unbounded
// database/sql or pgxpool connections and gatewayd can share one primary pool.
package pgpoolcfg

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
)

const (
	DefaultSharedMaxConns int32 = 25
	DefaultStoreMaxConns  int32 = 8
	DefaultConnMaxLife          = 30 * time.Minute
	DefaultConnMaxIdle          = 5 * time.Minute
)

func envPositiveInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}

// ConfigureSQLDB applies bounded connection-pool defaults to a database/sql DB
// (overridable via AEGIS_PG_STORE_MAX_CONNS).
func ConfigureSQLDB(db *sql.DB, defaultMaxOpen int) {
	if db == nil {
		return
	}
	if defaultMaxOpen <= 0 {
		defaultMaxOpen = int(DefaultStoreMaxConns)
	}
	maxOpen := envPositiveInt("AEGIS_PG_STORE_MAX_CONNS", defaultMaxOpen)
	maxIdle := maxOpen / 2
	if maxIdle < 2 {
		maxIdle = 2
	}
	if maxIdle > maxOpen {
		maxIdle = maxOpen
	}
	db.SetMaxOpenConns(maxOpen)
	db.SetMaxIdleConns(maxIdle)
	db.SetConnMaxLifetime(DefaultConnMaxLife)
	db.SetConnMaxIdleTime(DefaultConnMaxIdle)
}

// NewPool opens a bounded pgxpool.Pool with explicit MaxConns, MinConns, and
// connection lifetime limits. When envKey is non-empty, its positive integer
// value overrides defaultMaxConns.
func NewPool(ctx context.Context, dsn string, defaultMaxConns int32, envKey string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("pgpoolcfg: parse config: %w", err)
	}
	if defaultMaxConns <= 0 {
		defaultMaxConns = DefaultStoreMaxConns
	}
	maxConns := defaultMaxConns
	if envKey != "" {
		maxConns = int32(envPositiveInt(envKey, int(defaultMaxConns)))
	}
	cfg.MaxConns = maxConns
	if cfg.MinConns <= 0 {
		cfg.MinConns = 1
	}
	if cfg.MinConns > cfg.MaxConns {
		cfg.MinConns = cfg.MaxConns
	}
	cfg.MaxConnLifetime = DefaultConnMaxLife
	cfg.MaxConnIdleTime = DefaultConnMaxIdle
	return pgxpool.NewWithConfig(ctx, cfg)
}

// OpenSharedSQLDB wraps an existing *pgxpool.Pool in a *sql.DB adapter so
// legacy database/sql stores share the primary pgxpool without opening extra
// PostgreSQL server connections.
func OpenSharedSQLDB(pool *pgxpool.Pool) *sql.DB {
	if pool == nil {
		return nil
	}
	return stdlib.OpenDBFromPool(pool)
}
