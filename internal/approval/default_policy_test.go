package approval

import (
	"bytes"
	"os"
	"testing"
)

func TestDefaultPolicy(t *testing.T) {
	deployed, err := os.ReadFile("../../deploy/aegis_permissions.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(deployed, defaultPermissions) {
		t.Error("deploy/aegis_permissions.yaml and default_permissions.yaml differ")
	}
	p := DefaultPolicyConfig()
	for tool, want := range map[string]Decision{
		"aegis_list_runs":        DecisionAllow,
		"aegis_work_item_create": DecisionAsk,
		"aegis_ws_record_upsert": DecisionAsk,
		"aegis_suspend":          DecisionAsk,
		"tool_added_tomorrow":    DecisionAsk,
	} {
		if got := p.Evaluate(tool, "{}"); got != want {
			t.Errorf("%s: %s want %s", tool, got, want)
		}
	}
}
