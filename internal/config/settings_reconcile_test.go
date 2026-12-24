package config

import "testing"

func TestReconcileSettingsMapPreservesUnknown(t *testing.T) {
	merged := ReconcileSettingsMap(
		map[string]any{"legacy_flag": true, "a": 1},
		map[string]any{"a": 2, "b": "new"},
	)
	if merged["legacy_flag"] != true || merged["a"] != 2 || merged["b"] != "new" {
		t.Fatalf("unexpected merge: %+v", merged)
	}
}
