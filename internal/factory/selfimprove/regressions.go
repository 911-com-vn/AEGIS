package selfimprove

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

const regressionsHeading = "## Regressions addressed"
const evaluationHeading = "## Evaluation comparison (Before vs After)"

// RenderRegressions renders the immutable "Regressions addressed" section from
// the snapshot of failures claimed by the proposal. Deterministic: sorted by
// scorer result ID, one line per claimed failure, every scor_ linked.
func RenderRegressions(proposalID string, failures []Failure) string {
	ordered := append([]Failure(nil), failures...)
	sort.Slice(ordered, func(i, j int) bool {
		return ordered[i].ScorerResultID < ordered[j].ScorerResultID
	})
	var b strings.Builder
	b.WriteString(regressionsHeading)
	b.WriteByte('\n')
	workItems := map[string]bool{}
	for _, f := range ordered {
		wi := f.WorkItemID
		if wi == "" {
			wi = "(task)"
		} else {
			workItems[wi] = true
		}
		cls := f.Classification
		if cls == "" {
			cls = "failed"
		}
		run := f.RunID
		if run == "" {
			run = "-"
		}
		link := fmt.Sprintf("[%s](/api/v1/scorers/%s/results?result_id=%s)",
			f.ScorerResultID, f.ScorerSlug, f.ScorerResultID)
		fmt.Fprintf(&b, "- `%s` · `%s` → `%s` (score %.2f) · run `%s` · %s\n",
			wi, f.ScorerSlug, cls, f.Score, run, link)
	}
	fmt.Fprintf(&b, "_Evidence: %d failing scorer results across %d work items · proposal `%s`_\n",
		len(ordered), len(workItems), proposalID)
	return strings.TrimSuffix(b.String(), "\n")
}

// RenderEvaluationComparison renders the F20-D9 deterministic comparison table
// that must be attached to both PR bodies and console proposals when the
// regression gate passes.
func RenderEvaluationComparison(e EvalSummary) string {
	var b strings.Builder
	b.WriteString(evaluationHeading)
	b.WriteString("\n\n")
	b.WriteString("| Metric | Before | After | Delta |\n")
	b.WriteString("|---|---:|---:|---:|\n")
	fmt.Fprintf(&b, "| Score | %.4f | %.4f | %+.4f |\n", e.BaselineScore, e.CandidateScore, e.ScoreDelta)
	fmt.Fprintf(&b, "| Pass rate | - | - | %+.4f |\n", e.PassRateDelta)
	fmt.Fprintf(&b, "| Cost (tenths) | - | - | %+d |\n", e.CostDeltaTenths)
	fmt.Fprintf(&b, "| Duration (ms) | - | - | %+d |\n", e.DurationDeltaMS)
	fmt.Fprintf(&b, "| Regressions | - | - | %d |\n", len(e.Regressions))
	if e.SuiteSlug != "" {
		fmt.Fprintf(&b, "\n_Gate suite: `%s` · benchmark `%s`_\n", e.SuiteSlug, e.BenchmarkRunID)
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// RenderPRBody composes the final PR body with both deterministic sections and
// the immutable improvement trailer.
func RenderPRBody(proposalMD, evalComparisonMD, regressionsMD, proposalID string) string {
	parts := []string{}
	for _, s := range []string{proposalMD, evalComparisonMD, regressionsMD} {
		if strings.TrimSpace(s) != "" {
			parts = append(parts, strings.TrimSpace(s))
		}
	}
	parts = append(parts, "AEGIS-Improvement: "+proposalID)
	return strings.Join(parts, "\n\n") + "\n"
}

// escapeData quotes untrusted text as JSON string data for inclusion in prompts
// (prompt-injection hardening, §13.5). Backticks and newlines cannot break out
// of the quoted literal.
func escapeData(s string, maxRunes int) string {
	runes := []rune(s)
	truncated := false
	if maxRunes > 0 && len(runes) > maxRunes {
		runes = runes[:maxRunes]
		truncated = true
	}
	out := strconv.Quote(string(runes))
	if truncated {
		out += "...[truncated]"
	}
	return out
}
