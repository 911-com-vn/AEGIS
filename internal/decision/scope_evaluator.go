package decision

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

const (
	TaskScopeSmall  = "small"
	TaskScopeMedium = "medium"
	TaskScopeLarge  = "large"
)

// TaskScopeResult captures the calibrated scope tier for dynamic tool-call budgeting.
type TaskScopeResult struct {
	Scope      string  `json:"scope"` // "small" | "medium" | "large"
	Confidence float64 `json:"confidence"`
	Fallback   bool    `json:"fallback"`
}

var reScopeFilePath = regexp.MustCompile(`[A-Za-z0-9_.-]+/[A-Za-z0-9_./-]+\.[A-Za-z0-9]{1,8}`)

// DeterministicTaskScope estimates a task's scope ("small" | "medium" | "large")
// without network calls, used as the fail-open fallback for ClassifyTaskScope.
func DeterministicTaskScope(stage, title, body string) string {
	combined := strings.TrimSpace(title + "\n" + body)
	low := strings.ToLower(combined)
	stg := strings.ToLower(strings.TrimSpace(stage))

	seen := map[string]struct{}{}
	for _, m := range reScopeFilePath.FindAllString(combined, -1) {
		seen[m] = struct{}{}
	}
	fileCount := len(seen)

	broadSignals := 0
	for _, kw := range []string{"multi-subsystem", "deep adversarial", "full audit", "cross-cutting", "all routes", "security audit", "entire"} {
		if strings.Contains(low, kw) {
			broadSignals++
		}
	}

	if fileCount >= 4 || len(combined) >= 1200 || (stg == "security_scan" && (fileCount >= 3 || broadSignals > 0)) {
		return TaskScopeLarge
	}
	if fileCount >= 2 || len(combined) >= 450 || stg == "security_scan" || broadSignals > 0 {
		return TaskScopeMedium
	}
	return TaskScopeSmall
}

// ClassifyTaskScope uses Google Gemini Decision 2 ("scope_budget") to classify
// a stage run's investigation scope into small / medium / large so the Gateway
// can allocate an appropriate tool-call budget instead of a hardcoded constant.
// Always fails open to DeterministicTaskScope.
func (c *Client) ClassifyTaskScope(ctx context.Context, sovereign bool, stage, title, body string) TaskScopeResult {
	det := DeterministicTaskScope(stage, title, body)
	if sovereign {
		c.recordEvalFallback("scope_budget", "sovereign", 0)
		return TaskScopeResult{Scope: det, Fallback: true}
	}
	if !c.Enabled() {
		return TaskScopeResult{Scope: det, Fallback: true}
	}

	tTrim := strings.TrimSpace(title)
	if len(tTrim) > 200 {
		tTrim = tTrim[:200]
	}
	bTrim := strings.TrimSpace(body)
	if len(bTrim) > 1400 {
		bTrim = bTrim[:1400]
	}
	prompt := fmt.Sprintf(
		"Stage: %s\nTitle: %s\nDescription:\n%s",
		strings.TrimSpace(stage),
		tTrim,
		bTrim,
	)
	qs := map[string]Question{
		"scope": NewChoiceQuestion(
			"Classify the code-reading and tool-call scope of this engineering task.",
			map[string]string{
				TaskScopeSmall:  "focused 1-2 file change or targeted check",
				TaskScopeMedium: "moderate 3-5 file feature, fix, or focused review",
				TaskScopeLarge:  "broad multi-file or multi-subsystem security audit or refactor",
			},
		),
	}
	resp, err := c.EvaluateNamed(ctx, "scope_budget", sovereign, prompt, qs)
	if err != nil || resp == nil {
		return TaskScopeResult{Scope: det, Fallback: true}
	}
	ans, ok := resp.Answers["scope"]
	if !ok || ans.Confidence < 0.55 {
		return TaskScopeResult{Scope: det, Confidence: ans.Confidence, Fallback: true}
	}
	choice := strings.ToLower(strings.TrimSpace(ans.Choice))
	if choice != TaskScopeSmall && choice != TaskScopeMedium && choice != TaskScopeLarge {
		return TaskScopeResult{Scope: det, Confidence: ans.Confidence, Fallback: true}
	}
	return TaskScopeResult{
		Scope:      choice,
		Confidence: ans.Confidence,
		Fallback:   false,
	}
}
