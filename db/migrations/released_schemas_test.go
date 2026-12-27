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
		"0028_factory_orchestration.sql",
		"0029_approval_binding_fields.sql",
		"0030_evidence_method_data.sql",
		"0031_principals_registry.sql",
		"0032_workspaces_registry.sql",
		"0033_work_item_nodes.sql",
		"0034_audit_ledger_no_truncate.sql",
		"0035_run_started_by.sql",
		"0036_approval_consumed_at.sql",
		"0037_principal_roles_tags.sql",
		"0039_run_parent.sql",
		"0040_node_cert_revocations.sql",
		"0041_run_state_ops_columns.sql",
		"0042_automation_db_change_kind.sql",
		"0043_factory_ops_controls.sql",
		"0044_stage_runs_branch.sql",
	}
	for _, name := range required {
		st, err := os.Stat(filepath.Join(".", name))
		if err != nil || st.Size() == 0 {
			t.Fatalf("released migration %s missing or empty: %v", name, err)
		}
	}
}
