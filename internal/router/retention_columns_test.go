package router

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/aegis/aegis/internal/cluster"
)

// The prune statements are the only place in the repo that names a timestamp
// column per retention table. A wrong name does not fail the build and used
// not to fail the prune either - every error was swallowed as "table absent
// on an older schema" - so webhook_call_history and non_secret_state_snapshots
// were pruned by a created_at column they do not have, on every run, while
// the log reported a completed prune.
//
// This pins each column to the migration DDL that creates the table, so
// renaming a column in a migration without updating retentionColumn fails
// here instead of silently in production.
func TestRetentionColumnsExistInMigrations(t *testing.T) {
	dir := filepath.Join("..", "..", "db", "migrations")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read migrations dir: %v", err)
	}
	ddl := map[string]string{}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".sql" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", e.Name(), err)
		}
		ddl[e.Name()] = string(b)
	}

	columns := map[string]string{
		// Pruned by RunRetentionPrune with the 90-day cutoff.
		"auth_event_journal":        "created_at",
		"diagnostic_bundle_records": "created_at",
	}
	for table, column := range retentionColumn {
		columns[table] = column
	}

	for table, column := range columns {
		stmt := regexp.MustCompile(`(?is)CREATE TABLE IF NOT EXISTS\s+` + regexp.QuoteMeta(table) + `\s*\((.*?)\);`)
		var body, from string
		for name, sql := range ddl {
			if m := stmt.FindStringSubmatch(sql); m != nil {
				body, from = m[1], name
				break
			}
		}
		if body == "" {
			t.Errorf("no CREATE TABLE for %q in db/migrations", table)
			continue
		}
		if !regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(column) + `\b`).MatchString(body) {
			t.Errorf("%s: column %q is not defined by %s - the prune would fail at runtime", table, column, from)
		}
	}
}

// A rule the planner knows but retentionColumn does not is skipped silently,
// which is the same class of failure as pruning by a wrong column.
func TestEveryRetentionRuleHasAColumn(t *testing.T) {
	for _, r := range cluster.DefaultRetentionRules {
		if _, ok := retentionColumn[r.Table]; !ok {
			t.Errorf("retention rule for %q has no entry in retentionColumn - it would never run", r.Table)
		}
	}
}

// The statement is built from allow-listed names only; guard the shape so a
// future edit cannot start interpolating a request value into it.
func TestRetentionStatementShape(t *testing.T) {
	got := retentionStatement("webhook_call_history", "received_at")
	want := "DELETE FROM webhook_call_history WHERE received_at < $1"
	if got != want {
		t.Errorf("retentionStatement = %q, want %q", got, want)
	}
}
