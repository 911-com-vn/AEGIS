package testutil

import (
	"net/url"
	"os"
	"strings"
	"testing"
)

// ExtractPostgresDBName parses the database name from either a postgres:// URL
// or a libpq keyword/value connection string.
func ExtractPostgresDBName(dsn string) string {
	raw := strings.TrimSpace(dsn)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "postgres://") || strings.HasPrefix(raw, "postgresql://") {
		u, err := url.Parse(raw)
		if err != nil {
			return ""
		}
		return strings.TrimPrefix(u.Path, "/")
	}
	for _, tok := range strings.Fields(raw) {
		if strings.HasPrefix(strings.ToLower(tok), "dbname=") {
			return strings.Trim(tok[len("dbname="):], `"'`)
		}
	}
	return ""
}

// IsSafeTestDSN reports whether dsn points to a dedicated test database (its
// database name contains "test", case-insensitive) or the explicit override
// AEGIS_ALLOW_UNSAFE_TEST_DB=1 is set (used by ephemeral CI containers).
func IsSafeTestDSN(dsn string) (bool, string) {
	if os.Getenv("AEGIS_ALLOW_UNSAFE_TEST_DB") == "1" {
		return true, ""
	}
	db := ExtractPostgresDBName(dsn)
	if db == "" {
		return false, "could not determine database name from DSN (set AEGIS_ALLOW_UNSAFE_TEST_DB=1 only for ephemeral CI DBs)"
	}
	if !strings.Contains(strings.ToLower(db), "test") {
		return false, "refusing to run destructive test against non-test database " + db + " (point AEGIS_TEST_PG at a *_test database or set AEGIS_ALLOW_UNSAFE_TEST_DB=1 in CI)"
	}
	return true, ""
}

// RequireSafeTestDSN aborts the test immediately if dsn targets a production
// database instead of a dedicated test database (WS4).
func RequireSafeTestDSN(t *testing.T, dsn string) {
	t.Helper()
	if ok, reason := IsSafeTestDSN(dsn); !ok {
		t.Fatalf("unsafe test database guard: %s", reason)
	}
}
