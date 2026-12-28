package eval

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// EvalEvidence is the local evidence available to a deterministic rubric (B6).
type EvalEvidence struct {
	Transcript string
	Artifacts  map[string]string
	ExitCode   *int
	JSON       map[string]any
}

// DeterministicResult is a label-mapped, zero-token evaluation result.
type DeterministicResult struct {
	Classification string
	Score          float64
	Passed         bool
	Reasoning      string
}

// EvaluateDeterministic runs x-aegis.evaluator: deterministic rules locally,
// with zero LLM tokens and zero cost (cost_tenths = 0), mapping the outcome onto
// the scorer's declared labels[] and passingScore.
func EvaluateDeterministic(sc *CompiledScorer, ev EvalEvidence) (DeterministicResult, error) {
	if sc.Evaluator != "deterministic" || len(sc.Rules) == 0 {
		return DeterministicResult{}, fmt.Errorf("deterministic evaluator has no rules")
	}
	notes := make([]string, 0, len(sc.Rules))
	allPass := true
	var explicitPass, explicitFail string
	for _, rule := range sc.Rules {
		ok, detail := evalRule(rule, ev)
		if !ok {
			allPass = false
		}
		notes = append(notes, detail)
		if ok && rule.PassLabel != "" {
			explicitPass = rule.PassLabel
		}
		if !ok && rule.FailLabel != "" {
			explicitFail = rule.FailLabel
		}
	}
	var label Label
	if allPass {
		if explicitPass != "" {
			var found bool
			label, found = sc.LabelByValue[explicitPass]
			if !found {
				return DeterministicResult{}, fmt.Errorf("unknown pass_label %q", explicitPass)
			}
		} else {
			label = bestLabel(sc, true)
		}
	} else {
		if explicitFail != "" {
			var found bool
			label, found = sc.LabelByValue[explicitFail]
			if !found {
				return DeterministicResult{}, fmt.Errorf("unknown fail_label %q", explicitFail)
			}
		} else {
			label = bestLabel(sc, false)
		}
	}
	return DeterministicResult{
		Classification: label.Value,
		Score:          label.Score,
		Passed:         label.Score >= sc.PassingScore,
		Reasoning:      "[deterministic] " + strings.Join(notes, "; "),
	}, nil
}

func bestLabel(sc *CompiledScorer, wantPass bool) Label {
	var best Label
	found := false
	for _, l := range sc.Labels {
		if wantPass && l.Score < sc.PassingScore {
			continue
		}
		if !wantPass && l.Score >= sc.PassingScore {
			continue
		}
		if !found || (wantPass && l.Score > best.Score) || (!wantPass && l.Score < best.Score) {
			best, found = l, true
		}
	}
	if !found {
		// Fall back deterministically to lowest/highest declared label.
		sorted := append([]Label{}, sc.Labels...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].Score < sorted[j].Score })
		if wantPass {
			return sorted[len(sorted)-1]
		}
		return sorted[0]
	}
	return best
}

func evalRule(rule DeterministicRule, ev EvalEvidence) (bool, string) {
	switch rule.Type {
	case "regex_match":
		re, err := regexp.Compile(rule.Pattern)
		if err != nil {
			return false, fmt.Sprintf("regex_match invalid pattern: %v", err)
		}
		text := ev.Transcript
		if rule.Artifact != "" {
			text = ev.Artifacts[rule.Artifact]
		}
		if re.MatchString(text) {
			return true, fmt.Sprintf("regex_match(%q) ok", rule.Pattern)
		}
		return false, fmt.Sprintf("regex_match(%q) failed", rule.Pattern)
	case "required_artifact":
		if v, ok := ev.Artifacts[rule.Artifact]; ok && strings.TrimSpace(v) != "" {
			return true, fmt.Sprintf("required_artifact(%q) ok", rule.Artifact)
		}
		return false, fmt.Sprintf("required_artifact(%q) missing", rule.Artifact)
	case "exit_code":
		want := 0
		if rule.ExitCode != nil {
			want = *rule.ExitCode
		}
		if ev.ExitCode != nil && *ev.ExitCode == want {
			return true, fmt.Sprintf("exit_code=%d ok", want)
		}
		got := "nil"
		if ev.ExitCode != nil {
			got = fmt.Sprintf("%d", *ev.ExitCode)
		}
		return false, fmt.Sprintf("exit_code want %d got %s", want, got)
	case "json_schema":
		ok, why := checkSimpleJSONSchema(rule.Schema, ev.JSON)
		if ok {
			return true, "json_schema ok"
		}
		return false, "json_schema failed: " + why
	case "diff_max_added":
		if rule.MaxAddedLines == nil || *rule.MaxAddedLines <= 0 {
			return false, "diff_max_added missing positive max_added_lines"
		}
		verify, _ := ev.JSON["_verify"].(map[string]any)
		added, ok := floatVal(verify["diff_added"])
		if !ok {
			return false, "diff_max_added missing _verify.diff_added"
		}
		if int(added) <= *rule.MaxAddedLines {
			return true, fmt.Sprintf("diff_max_added(%d <= %d) ok", int(added), *rule.MaxAddedLines)
		}
		return false, fmt.Sprintf("diff_max_added exceeded (%d > %d)", int(added), *rule.MaxAddedLines)
	case "forbidden_paths_clean":
		verify, _ := ev.JSON["_verify"].(map[string]any)
		if verify == nil {
			return false, "forbidden_paths_clean missing _verify"
		}
		if okFlag, ok := verify["forbidden_ok"].(bool); ok && okFlag {
			return true, "forbidden_paths_clean ok"
		}
		return false, fmt.Sprintf("forbidden_paths_clean failed: %v", verify["forbidden_touched"])
	case "harness_passed":
		verify, _ := ev.JSON["_verify"].(map[string]any)
		if ok, _ := verify["passed"].(bool); ok {
			return true, "the harness accepted the work"
		}
		why, _ := verify["prove_reason"].(string)
		tail, _ := verify["output_tail"].(string)
		if len(tail) > 1500 {
			tail = strings.ToValidUTF8(tail[len(tail)-1500:], "")
		}
		return false, strings.TrimSpace("the harness refused the work: " + why + "\n" + tail)
	default:
		return false, "unknown rule type " + rule.Type
	}
}

// checkSimpleJSONSchema checks the deterministic subset used by rubric rules:
// top-level type, required[] and properties.<name>.type.
func checkSimpleJSONSchema(schemaStr string, data map[string]any) (bool, string) {
	var schema map[string]any
	if err := json.Unmarshal([]byte(schemaStr), &schema); err != nil {
		return false, "invalid schema JSON"
	}
	if t, ok := schema["type"].(string); ok && t == "object" && data == nil {
		return false, "expected object"
	}
	if req, ok := schema["required"].([]any); ok {
		for _, r := range req {
			key, _ := r.(string)
			if _, exists := data[key]; !exists {
				return false, "missing required key " + key
			}
		}
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		for key, pv := range props {
			v, exists := data[key]
			if !exists {
				continue
			}
			pm, _ := pv.(map[string]any)
			want, _ := pm["type"].(string)
			if !matchesJSONType(want, v) {
				return false, fmt.Sprintf("key %q expected %s", key, want)
			}
		}
	}
	return true, ""
}

func matchesJSONType(want string, v any) bool {
	switch want {
	case "", "any":
		return true
	case "string":
		_, ok := v.(string)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "number":
		_, ok := v.(float64)
		return ok
	case "integer":
		f, ok := v.(float64)
		return ok && f == float64(int(f))
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	default:
		return true
	}
}
