package workitem

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/aegis/aegis/internal/factory/blueprint"
)

const verifyOutputKey = "_verify"

var reFullSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

// HarnessVerifyPayloadFromJSON decodes raw JSON bytes from a trusted NATS
// terminal envelope and extracts what the daemon vouches for: harness_verify via
// HarnessVerifyPayload, and harness_evidence.
func HarnessVerifyPayloadFromJSON(raw []byte) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil
	}
	out := HarnessVerifyPayload(m)
	if ev, ok := sanitizeEvidence(m["harness_evidence"]); ok {
		if out == nil {
			out = map[string]any{}
		}
		out[evidenceOutputKey] = ev
	}
	return out
}

// HarnessVerifyPayload extracts the daemon-produced harness_verify structure
// from a trusted NATS terminal run envelope. Returns nil when absent or
// malformed so legacy runs keep exact nil outputJSON semantics.
func HarnessVerifyPayload(evData map[string]any) map[string]any {
	if len(evData) == 0 {
		return nil
	}
	raw, ok := evData["harness_verify"].(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	clean := sanitizeHarnessVerify(raw)
	if len(clean) == 0 {
		return nil
	}
	return map[string]any{verifyOutputKey: clean}
}

func sanitizeHarnessVerify(raw map[string]any) map[string]any {
	out := make(map[string]any, 10)
	if v, ok := toInt(raw["exit_code"]); ok {
		out["exit_code"] = v
	}
	if v, ok := toInt(raw["runtime_ms"]); ok {
		if v < 0 {
			v = 0
		}
		out["runtime_ms"] = v
	}
	if v, ok := toInt(raw["diff_added"]); ok {
		if v < 0 {
			v = 0
		}
		out["diff_added"] = v
	}
	if v, ok := toInt(raw["diff_deleted"]); ok {
		if v < 0 {
			v = 0
		}
		out["diff_deleted"] = v
	}
	if v, ok := toInt(raw["max_added_lines"]); ok {
		if v < 0 {
			v = 0
		}
		out["max_added_lines"] = v
	}
	if v, ok := raw["diff_ok"].(bool); ok {
		out["diff_ok"] = v
	}
	if v, ok := raw["forbidden_ok"].(bool); ok {
		out["forbidden_ok"] = v
	}
	if v, ok := raw["passed"].(bool); ok {
		out["passed"] = v
	}
	if v, ok := raw["suite_ok"].(bool); ok {
		out["suite_ok"] = v
	}
	if v, ok := raw["hidden_ok"].(bool); ok {
		out["hidden_ok"] = v
	}
	if v, ok := raw["red_before_ok"].(bool); ok {
		out["red_before_ok"] = v
	}
	if v, ok := raw["green_after_ok"].(bool); ok {
		out["green_after_ok"] = v
	}
	if v, ok := toInt(raw["before_exit_code"]); ok {
		out["before_exit_code"] = v
	}
	if v, ok := toInt(raw["after_exit_code"]); ok {
		out["after_exit_code"] = v
	}
	if s, ok := raw["proof_mode"].(string); ok && s != "" {
		out["proof_mode"] = strings.TrimSpace(s)
	}
	if s, ok := raw["base_sha"].(string); ok && s != "" {
		out["base_sha"] = strings.TrimSpace(s)
	}
	for _, key := range []string{"commit_sha", "tree_sha"} {
		if s, _ := raw[key].(string); reFullSHA.MatchString(s) {
			out[key] = s
		}
	}
	if v, ok := toInt(raw["files_changed"]); ok && v >= 0 {
		out["files_changed"] = v
	}
	if s, ok := raw["prove_reason"].(string); ok && s != "" {
		out["prove_reason"] = strings.TrimSpace(s)
	}
	if s, ok := raw["risk_level"].(string); ok && (s == "low" || s == "medium" || s == "high") {
		out["risk_level"] = s
	}
	if v, ok := raw["risk_shadow_mode"].(bool); ok {
		out["risk_shadow_mode"] = v
	}
	if v, ok := toInt(raw["tests_lines_deleted"]); ok && v >= 0 {
		out["tests_lines_deleted"] = v
	}
	if reasons := stringSlice(raw["risk_reasons"]); len(reasons) > 0 {
		out["risk_reasons"] = reasons
	}
	if touched := stringSlice(raw["forbidden_touched"]); len(touched) > 0 {
		out["forbidden_touched"] = touched
	} else if _, exists := raw["forbidden_touched"]; exists {
		out["forbidden_touched"] = []string{}
	}
	if tail, ok := raw["output_tail"].(string); ok && tail != "" {
		if len(tail) > 4096 {
			tail = tail[len(tail)-4096:]
		}
		out["output_tail"] = strings.ToValidUTF8(tail, "")
	}
	return out
}

// AttachTrustedVerify strips any agent-forged _verify and _evidence keys from
// agentJSON and attaches the daemon-supplied ones from trustedJSON (if present).
func AttachTrustedVerify(agentJSON, trustedJSON map[string]any) map[string]any {
	out := make(map[string]any, len(agentJSON)+1)
	for k, v := range agentJSON {
		if k == verifyOutputKey || k == evidenceOutputKey {
			continue
		}
		out[k] = v
	}
	if trustedJSON != nil {
		if raw, ok := trustedJSON[verifyOutputKey].(map[string]any); ok && len(raw) > 0 {
			out[verifyOutputKey] = sanitizeHarnessVerify(raw)
		}
		if ev, ok := sanitizeEvidence(trustedJSON[evidenceOutputKey]); ok {
			out[evidenceOutputKey] = ev
		}
	}
	return out
}

// MergeTrustedOutputs merges agent-declared outputs with trusted daemon
// harness_verify outputs. Any agent-forged key with prefix "verify." is always
// stripped so an agent can never spoof verify.passed or diff/policy gates.
func MergeTrustedOutputs(outputText string, outputJSON map[string]any) map[string]any {
	agentOutputs := blueprint.ParseOutput(outputText).Outputs
	merged := make(map[string]any, len(agentOutputs)+8)
	for k, v := range agentOutputs {
		if strings.HasPrefix(strings.ToLower(k), "verify.") {
			continue
		}
		merged[k] = v
	}
	if outputJSON == nil {
		return merged
	}
	verify, ok := outputJSON[verifyOutputKey].(map[string]any)
	if !ok || len(verify) == 0 {
		return merged
	}
	if v, ok := verify["passed"].(bool); ok {
		merged["verify.passed"] = v
	}
	if v, ok := toInt(verify["exit_code"]); ok {
		merged["verify.exit_code"] = v
	}
	if v, ok := toInt(verify["runtime_ms"]); ok {
		merged["verify.runtime_ms"] = v
	}
	if v, ok := toInt(verify["diff_added"]); ok {
		merged["verify.diff_added"] = v
	}
	if v, ok := toInt(verify["diff_deleted"]); ok {
		merged["verify.diff_deleted"] = v
	}
	if v, ok := verify["diff_ok"].(bool); ok {
		merged["verify.diff_ok"] = v
	}
	if v, ok := verify["forbidden_ok"].(bool); ok {
		merged["verify.forbidden_ok"] = v
	}
	touched := stringSlice(verify["forbidden_touched"])
	merged["verify.forbidden_touched_count"] = len(touched)
	if v, ok := verify["suite_ok"].(bool); ok {
		merged["verify.suite_ok"] = v
	}
	if v, ok := verify["red_before_ok"].(bool); ok {
		merged["verify.red_before_ok"] = v
	}
	if v, ok := verify["green_after_ok"].(bool); ok {
		merged["verify.green_after_ok"] = v
	}
	if s, ok := verify["proof_mode"].(string); ok && s != "" {
		merged["verify.proof_mode"] = s
	}
	if s, ok := verify["risk_level"].(string); ok && s != "" {
		merged["verify.risk_level"] = s
	}
	if v, ok := verify["risk_shadow_mode"].(bool); ok {
		merged["verify.risk_shadow_mode"] = v
	}
	if v, ok := toInt(verify["tests_lines_deleted"]); ok {
		merged["verify.tests_lines_deleted"] = v
	}
	return merged
}

// VerifyForbiddenTouched returns the list of forbidden paths reported by the
// trusted harness verifier, or nil when none were touched.
func VerifyForbiddenTouched(outputJSON map[string]any) []string {
	if outputJSON == nil {
		return nil
	}
	verify, ok := outputJSON[verifyOutputKey].(map[string]any)
	if !ok {
		return nil
	}
	if okFlag, hasFlag := verify["forbidden_ok"].(bool); hasFlag && okFlag {
		return nil
	}
	return stringSlice(verify["forbidden_touched"])
}

// BuildVerifyContext constructs the taskCtx["verify"] spec dispatched to
// node-daemon when a stage declares any harness verification gate.
func BuildVerifyContext(spec blueprint.StageSpec, wi WorkItem) map[string]any {
	if hidden, ok := wi.SourceRef["hidden_tests"].(map[string]any); ok && wi.Source == "benchmark" {
		// The task may start from a commit that is older than the scripts of
		// the stage. Its own tests decide, and nobody in the item hears about it.
		if len(spec.VerifyCommands) == 0 && spec.MaxAddedLines <= 0 && len(spec.ForbiddenPaths) == 0 && !spec.ProveRedGreen && !spec.RiskSort {
			return nil
		}
		out := map[string]any{"hidden_tests": hidden, "timeout_sec": max(spec.VerifyTimeoutSec, 600)}
		if spec.MaxAddedLines > 0 {
			out["max_added_lines"] = spec.MaxAddedLines
		}
		if len(spec.ForbiddenPaths) > 0 {
			out["forbidden_paths"] = append([]string(nil), spec.ForbiddenPaths...)
		}
		return out
	}
	if len(spec.VerifyCommands) == 0 && spec.MaxAddedLines <= 0 && len(spec.ForbiddenPaths) == 0 && !spec.ProveRedGreen && !spec.RiskSort {
		return nil
	}
	out := map[string]any{}
	if len(spec.VerifyCommands) > 0 {
		out["commands"] = append([]string(nil), spec.VerifyCommands...)
	}
	timeoutSec := spec.VerifyTimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 300
	}
	out["timeout_sec"] = timeoutSec
	if spec.MaxAddedLines > 0 {
		out["max_added_lines"] = spec.MaxAddedLines
	}
	if len(spec.ForbiddenPaths) > 0 {
		out["forbidden_paths"] = append([]string(nil), spec.ForbiddenPaths...)
	}
	if spec.ProveRedGreen {
		out["prove_red_green"] = true
		if strings.TrimSpace(spec.ProveTestCommand) != "" {
			out["prove_test_command"] = strings.TrimSpace(spec.ProveTestCommand)
		}
		if len(spec.ProveTestFiles) > 0 {
			out["prove_test_files"] = append([]string(nil), spec.ProveTestFiles...)
		}
	}
	if spec.RiskSort {
		out["risk_sort"] = true
		if spec.RiskShadowMode != nil {
			out["risk_shadow_mode"] = *spec.RiskShadowMode
		} else {
			out["risk_shadow_mode"] = true
		}
	}
	if sha, _ := wi.SourceRef["ref"].(string); workspaceRef.MatchString(sha) {
		out["base_ref"] = sha
	}
	return out
}

// IsTrustedVerifyOutputKey reports whether a blueprint condition output key
// belongs to the system-owned verify.* namespace.
func IsTrustedVerifyOutputKey(key string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(key)), "verify.")
}

func toInt(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if n == float64(int(n)) {
			return int(n), true
		}
		return 0, false
	default:
		return 0, false
	}
}

func stringSlice(v any) []string {
	switch s := v.(type) {
	case []string:
		out := make([]string, 0, len(s))
		for _, item := range s {
			if t := strings.TrimSpace(item); t != "" {
				out = append(out, t)
			}
		}
		return out
	case []any:
		out := make([]string, 0, len(s))
		for _, item := range s {
			if t := strings.TrimSpace(fmt.Sprint(item)); t != "" && item != nil {
				out = append(out, t)
			}
		}
		return out
	default:
		return nil
	}
}
