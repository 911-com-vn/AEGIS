package metrics

import "testing"

func TestTelemetryOptOutAndSanitize(t *testing.T) {
	env := func(m map[string]string) func(string) string {
		return func(k string) string { return m[k] }
	}
	if TelemetryEnabled(env(map[string]string{"AEGIS_PRODUCT_TELEMETRY": "1", "DO_NOT_TRACK": "1"})) {
		t.Fatal("DO_NOT_TRACK must override opt-in")
	}
	if !TelemetryEnabled(env(map[string]string{"AEGIS_PRODUCT_TELEMETRY": "1"})) {
		t.Fatal("expected enabled when opted in without DO_NOT_TRACK")
	}
	clean := SanitizeHeartbeat(map[string]any{
		"version": "1.2.3",
		"ready":   true,
		"prompt":  "secret user prompt",
		"api_key": "sk-123",
	})
	if len(clean) != 2 || clean["version"] != "1.2.3" {
		t.Fatalf("unexpected sanitized heartbeat: %+v", clean)
	}
}
