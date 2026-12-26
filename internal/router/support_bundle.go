package router

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/redact"
	"github.com/gofiber/fiber/v3"
)

// F17-Δ18 #286: Redacted, byte-bounded diagnostic support bundle endpoint
// (adapted from Orca `src/main/observability/diagnostic-bundle-limits.ts`).
const MaxSupportBundleBytes = 256 * 1024

type SupportBundle struct {
	GeneratedAt      string         `json:"generated_at"`
	GoVersion        string         `json:"go_version"`
	GOOS             string         `json:"goos"`
	GOARCH           string         `json:"goarch"`
	TelemetryEnabled bool           `json:"telemetry_enabled"`
	Redacted         bool           `json:"redacted"`
	MaxBytes         int            `json:"max_bytes"`
	SessionFiles     []string       `json:"session_files"`
	RuntimeWiring    map[string]any `json:"runtime_wiring"`
}

func buildSupportBundle(d SystemWiringDeps) SupportBundle {
	files := []string{}
	if entries, err := os.ReadDir(filepath.Join("data", "agent_sessions")); err == nil {
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, "heartbeat-") || strings.HasPrefix(name, "lock-") || strings.HasPrefix(name, "daemon-") {
				files = append(files, name)
				if len(files) >= 64 {
					break
				}
			}
		}
	}
	return SupportBundle{
		GeneratedAt:      time.Now().UTC().Format(time.RFC3339),
		GoVersion:        runtime.Version(),
		GOOS:             runtime.GOOS,
		GOARCH:           runtime.GOARCH,
		TelemetryEnabled: metrics.TelemetryEnabled(os.Getenv),
		Redacted:         true,
		MaxBytes:         MaxSupportBundleBytes,
		SessionFiles:     files,
		RuntimeWiring: map[string]any{
			"followup_wired":     d.Followups != nil,
			"cards_wired":        d.ApprovalCards != nil,
			"auto_policy_wired":  d.AutoPolicy != nil,
			"mcp_access_wired":   d.MCPAccess != nil,
			"oauth_proxy_wired":  d.OAuthProxy != nil,
			"webhook_hist_wired": d.WebhookHistory != nil,
		},
	}
}

func handleSupportBundle(c fiber.Ctx, d SystemWiringDeps) error {
	bundle := buildSupportBundle(d)
	raw, err := json.Marshal(bundle)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	if len(raw) > MaxSupportBundleBytes {
		bundle.SessionFiles = nil
		raw, _ = json.Marshal(bundle)
	}
	// F17-Δ13 #173 + Δ7 #45: Always pass diagnostic bundle through card & provider secret scrubbers.
	clean := redact.ScrubProviderSecrets(redact.ScrubPaymentCards(string(raw)))
	if d.OpsDB != nil {
		p, _ := auth.PrincipalFrom(c)
		actor := p.ID
		if actor == "" {
			actor = "unknown"
		}
		bundleID := fmt.Sprintf("bndl_%d", time.Now().UnixNano())
		_ = d.OpsDB.RecordDiagnosticBundle(c.Context(), bundleID, actor, len(clean), true)
	}
	c.Set("Content-Type", "application/json")
	c.Set("X-Support-Bundle-Redacted", "true")
	return c.Status(http.StatusOK).SendString(clean)
}
