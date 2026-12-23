package metrics

import "strings"

// F17-Δ5 #17: Privacy-first product telemetry opt-out contract.
// DO_NOT_TRACK=1 always overrides opt-in flags, and sanitized heartbeats
// never carry prompts, files, secrets, or logs.

var forbiddenTelemetryKeys = map[string]bool{
	"prompt": true, "prompts": true, "content": true, "file": true,
	"files": true, "secret": true, "token": true, "api_key": true,
	"log": true, "logs": true, "conversation": true,
}

func TelemetryEnabled(getenv func(string) string) bool {
	if getenv == nil {
		return false
	}
	if isTruthy(getenv("DO_NOT_TRACK")) || isTruthy(getenv("AEGIS_TELEMETRY_DISABLED")) {
		return false
	}
	return isTruthy(getenv("AEGIS_PRODUCT_TELEMETRY"))
}

func SanitizeHeartbeat(payload map[string]any) map[string]any {
	out := make(map[string]any, len(payload))
	for k, v := range payload {
		if forbiddenTelemetryKeys[strings.ToLower(strings.TrimSpace(k))] {
			continue
		}
		out[k] = v
	}
	return out
}

func isTruthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}
