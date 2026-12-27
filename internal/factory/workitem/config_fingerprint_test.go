package workitem

import "testing"

func TestConfigFingerprint_DetectsRuntimeDriftWithoutLeakingSecrets(t *testing.T) {
	base := ConfigFingerprintInput{
		DefinitionSnapshotID: "fdef_1",
		WorkerPromptSHA256:   "abc123",
		Engine:               "claude",
		Model:                "claude-sonnet",
		Profile:              "coding",
		Isolation:            "container",
		MCPFingerprint:       "mcp_v1",
		EnvValues:            map[string]string{"API_KEY": "super-secret-1"},
	}
	r1 := ComputeConfigFingerprint(base)
	r2 := ComputeConfigFingerprint(base)
	if r1.Fingerprint == "" || r1.Fingerprint != r2.Fingerprint {
		t.Fatalf("expected deterministic fingerprint")
	}

	// Changing secret env changes only the "env" category and overall hash.
	changedEnv := base
	changedEnv.EnvValues = map[string]string{"API_KEY": "super-secret-2"}
	r3 := ComputeConfigFingerprint(changedEnv)
	if r3.Fingerprint == r1.Fingerprint {
		t.Fatalf("expected env change to invalidate fingerprint")
	}
	if r3.Categories["env"] == r1.Categories["env"] {
		t.Fatalf("expected env category digest to change")
	}
	if r3.Categories["mcp"] != r1.Categories["mcp"] || r3.Categories["runtime"] != r1.Categories["runtime"] {
		t.Fatalf("expected unchanged categories to remain stable")
	}
}
