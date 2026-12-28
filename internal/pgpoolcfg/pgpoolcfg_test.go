package pgpoolcfg

import (
	"database/sql"
	"testing"

	_ "github.com/jackc/pgx/v5/stdlib"
)

func TestConfigureSQLDBAppliesBoundsAndEnvOverride(t *testing.T) {
	db, err := sql.Open("pgx", "postgres://user:pass@127.0.0.1:1/dummy")
	if err != nil {
		t.Fatalf("sql.Open: %v", err)
	}
	defer db.Close()

	t.Setenv("AEGIS_PG_STORE_MAX_CONNS", "")
	ConfigureSQLDB(db, 10)
	if got := db.Stats().MaxOpenConnections; got != 10 {
		t.Fatalf("expected MaxOpenConnections=10, got %d", got)
	}

	t.Setenv("AEGIS_PG_STORE_MAX_CONNS", "6")
	ConfigureSQLDB(db, 10)
	if got := db.Stats().MaxOpenConnections; got != 6 {
		t.Fatalf("expected env override MaxOpenConnections=6, got %d", got)
	}
}
