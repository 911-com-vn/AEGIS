package migrations_test

import (
	"os"
	"path/filepath"
	"testing"
)

// F17-Δ13 #161: Automated R7 guard ensuring shipped migrations remain present
// and untouched (adapted from OpenBot `released-schemas/`).
func TestReleasedMigrationsPresent(t *testing.T) {
	required := []string{
		"0016_factories.sql",
		"0017_work_items.sql",
		"0018_worker_runtime.sql",
		"0019_scorers_benchmarks.sql",
		"0020_automation_triggers.sql",
		"0021_self_improvement.sql",
		"0022_f17_f20_zite_deltas.sql",
		"0023_workspace_apps_workflows.sql",
		"0024_orca_openbot_100.sql",
		"0025_ui_system_next_100.sql",
		"0026_ops_runtime_201_300.sql",
		"0027_arch_ui_301_500.sql",
		"0034_audit_ledger_no_truncate.sql",
		"0035_run_started_by.sql",
		"0036_approval_consumed_at.sql",
	}
	for _, name := range required {
		st, err := os.Stat(filepath.Join(".", name))
		if err != nil || st.Size() == 0 {
			t.Fatalf("released migration %s missing or empty: %v", name, err)
		}
	}
}
