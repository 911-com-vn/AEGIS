package workitem

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// ConfigFingerprintInput captures ONLY runtime-significant inputs that affect
// what a warm agent session saw or is permitted to do (Paperclip Wave 4).
// Display metadata (titles, descriptions, updated_at) is deliberately excluded
// so cosmetic edits never discard warm provider sessions.
type ConfigFingerprintInput struct {
	DefinitionSnapshotID string
	WorkerPromptSHA256   string
	Engine               string
	Model                string
	Profile              string
	ReasoningLevel       string
	Isolation            string
	MCPFingerprint       string
	// EnvValues maps projected variable names to their runtime values; values
	// are hashed immediately and NEVER emitted or logged in plaintext.
	EnvValues map[string]string
}

// ConfigFingerprintResult carries the overall session fingerprint plus
// non-sensitive per-category digests so node-daemon can log safe drift
// categories (e.g. ["mcp", "env"]) without exposing secrets.
type ConfigFingerprintResult struct {
	Fingerprint string            `json:"fingerprint"`
	Categories  map[string]string `json:"categories"`
}

func sha256Hex(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		_, _ = fmt.Fprintf(h, "%s\x00", p)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func ComputeConfigFingerprint(in ConfigFingerprintInput) ConfigFingerprintResult {
	envKeys := make([]string, 0, len(in.EnvValues))
	for k := range in.EnvValues {
		envKeys = append(envKeys, k)
	}
	sort.Strings(envKeys)
	envParts := make([]string, 0, len(envKeys)*2)
	for _, k := range envKeys {
		envParts = append(envParts, k, sha256Hex(in.EnvValues[k]))
	}

	cats := map[string]string{
		"definition": sha256Hex(strings.TrimSpace(in.DefinitionSnapshotID), strings.TrimSpace(in.WorkerPromptSHA256)),
		"runtime":    sha256Hex(strings.TrimSpace(in.Engine), strings.TrimSpace(in.Model), strings.TrimSpace(in.Profile), strings.TrimSpace(in.ReasoningLevel), strings.TrimSpace(in.Isolation)),
		"mcp":        sha256Hex(strings.TrimSpace(in.MCPFingerprint)),
		"env":        sha256Hex(envParts...),
	}
	overall := sha256Hex(cats["definition"], cats["runtime"], cats["mcp"], cats["env"])
	return ConfigFingerprintResult{
		Fingerprint: overall,
		Categories:  cats,
	}
}
