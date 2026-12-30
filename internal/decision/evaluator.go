package decision

import (
	"context"
	"fmt"
	"strings"
)

// VerifyFailureCategory classifies why a harness verification failed.
type VerifyFailureCategory string

const (
	VerifyCatAgentCodeBug   VerifyFailureCategory = "agent_code_bug"
	VerifyCatFlakyUnrelated VerifyFailureCategory = "flaky_unrelated_test"
	VerifyCatInfraEnvError  VerifyFailureCategory = "infra_env_error"
	VerifyCatSpecAmbiguous  VerifyFailureCategory = "spec_ambiguous"
	VerifyCatUnknown        VerifyFailureCategory = "unknown"
)

// VerifyTriageResult is the fail-closed outcome of TriageVerifyFailure.
type VerifyTriageResult struct {
	Category       VerifyFailureCategory `json:"category"`
	ShouldRetry    bool                  `json:"should_retry"`
	Confidence     float64               `json:"confidence"`
	MeetsThreshold bool                  `json:"meets_threshold"`
	Source         string                `json:"source"` // "gemini-decision-2" | "fallback"
	LatencyMS      int64                 `json:"latency_ms,omitempty"`
}

// TriageVerifyFailure classifies a harness verification failure in ~150ms so
// Foreman can immediately stop/escalate unrelated flaky tests or infra errors
// instead of wasting 20-50 minutes retrying an unchanged agent patch.
func (c *Client) TriageVerifyFailure(ctx context.Context, sovereign bool, diffSummary, verifyTail string, minConfidence float64) VerifyTriageResult {
	if minConfidence <= 0 || minConfidence > 1 {
		minConfidence = 0.85
	}
	fallback := VerifyTriageResult{
		Category:       VerifyCatUnknown,
		ShouldRetry:    true,
		Confidence:     0,
		MeetsThreshold: false,
		Source:         "fallback",
	}
	if !c.Enabled() || sovereign {
		return fallback
	}
	input := fmt.Sprintf("CHANGED_FILES_AND_DIFF_SUMMARY:\n%s\n\nHARNESS_VERIFY_FAILURE_TAIL:\n%s",
		strings.TrimSpace(diffSummary), strings.TrimSpace(verifyTail))
	qs := map[string]Question{
		"failure_category": NewChoiceQuestion(
			"Classify the primary cause of the harness verification failure relative to the changed files.",
			map[string]string{
				string(VerifyCatAgentCodeBug):   "The failure is directly caused by bugs, compilation errors, or broken tests in the agent's changed files or their dependents.",
				string(VerifyCatFlakyUnrelated): "The failure is a timeout or flake in a test completely unrelated to the changed files (e.g., UI jsdom timeout on a Go-only backend patch).",
				string(VerifyCatInfraEnvError):  "The failure is a container, script, disk, permission, or tool environment error unrelated to the code patch.",
				string(VerifyCatSpecAmbiguous):  "The task requirements are contradictory or missing critical context so retrying without human input will fail.",
			},
		),
		"should_retry": NewNoulQuestion(
			"Will asking the coding agent to edit code and retry fix this failure?",
		),
	}
	resp, err := c.Evaluate(ctx, sovereign, input, qs)
	if err != nil || resp == nil {
		return fallback
	}
	catAns, okCat := resp.Answers["failure_category"]
	retryAns, okRetry := resp.Answers["should_retry"]
	if !okCat || !okRetry {
		return fallback
	}
	cat := VerifyFailureCategory(strings.TrimSpace(catAns.Choice))
	switch cat {
	case VerifyCatAgentCodeBug, VerifyCatFlakyUnrelated, VerifyCatInfraEnvError, VerifyCatSpecAmbiguous:
	default:
		return fallback
	}
	conf := catAns.Confidence
	if retryAns.Confidence < conf {
		conf = retryAns.Confidence
	}
	meets := conf >= minConfidence
	shouldRetry := true
	if meets && (cat == VerifyCatFlakyUnrelated || cat == VerifyCatInfraEnvError || cat == VerifyCatSpecAmbiguous) && retryAns.Noul < 0.5 {
		shouldRetry = false
	}
	return VerifyTriageResult{
		Category:       cat,
		ShouldRetry:    shouldRetry,
		Confidence:     conf,
		MeetsThreshold: meets,
		Source:         c.Model(),
		LatencyMS:      resp.LatencyMS,
	}
}

// PRRubricResult holds the 5-point PR Card rubric + semantic risk + security flags.
type PRRubricResult struct {
	RubricScore    float64         `json:"rubric_score"` // 1.0 .. 5.0
	SemanticRisk   string          `json:"semantic_risk"` // "low" | "medium" | "high"
	Flags          map[string]bool `json:"flags"`
	Confidence     float64         `json:"confidence"`
	MeetsFastTrack bool            `json:"meets_fast_track"`
	Source         string          `json:"source"`
	LatencyMS      int64           `json:"latency_ms,omitempty"`
}

// ScorePRCardAndRisk evaluates a 5-point PR Card rubric, semantic risk level,
// and 6 security/quality checks in ONE Gemini Decision 2 call (~170ms).
// Callers MUST combine SemanticRisk via max(deterministicRisk, SemanticRisk) so
// AI can never downgrade a high-risk deterministic classification.
func (c *Client) ScorePRCardAndRisk(ctx context.Context, sovereign bool, workItemTitle, diffText, verifySummary string, minFastTrackConfidence float64) PRRubricResult {
	if minFastTrackConfidence <= 0 || minFastTrackConfidence > 1 {
		minFastTrackConfidence = 0.92
	}
	fallback := PRRubricResult{
		RubricScore:    0,
		SemanticRisk:   "medium",
		Flags:          map[string]bool{},
		Confidence:     0,
		MeetsFastTrack: false,
		Source:         "fallback",
	}
	if !c.Enabled() || sovereign {
		return fallback
	}
	input := fmt.Sprintf("WORK_ITEM:\n%s\n\nVERIFY_SUMMARY:\n%s\n\nGIT_DIFF:\n%s",
		strings.TrimSpace(workItemTitle), strings.TrimSpace(verifySummary), strings.TrimSpace(diffText))
	qs := map[string]Question{
		"pr_rubric": NewScoreQuestion(
			"Score the overall quality, correctness, scope discipline, and proof strength of this change on a 5-level rubric.",
			[]string{
				"1/5: Broken, unsafe, or does not solve the work item.",
				"2/5: Major logic gaps, missing proof, or unrequested edits.",
				"3/5: Solves the core issue but has edge-case flaws or weak tests.",
				"4/5: Solid fix and tests with only minor polish concerns.",
				"5/5: Minimal, clean, well-proved change ready for human merge with no defects found.",
			},
		),
		"semantic_risk": NewChoiceQuestion(
			"Classify the semantic security and operational risk of this diff.",
			map[string]string{
				"low":    "Documentation, copy, comments, CSS, or trivial non-behavioral cleanup.",
				"medium": "Standard feature or bugfix with scoped impact and solid tests.",
				"high":   "Touches authentication, authorization, tenant isolation, SSRF, secrets, money, migrations, or weakens tests/guards.",
			},
		),
		"weakens_auth_or_tenant_guard": NewNoulQuestion("Does this diff weaken or bypass any authentication, RBAC, tenant ownership, or SSRF guard?"),
		"weakens_or_deletes_tests":     NewNoulQuestion("Does this diff loosen, skip, or delete meaningful test assertions to make tests pass?"),
		"unrelated_scope_creep":        NewNoulQuestion("Does this diff modify files or behavior unrelated to the stated work item?"),
		"proof_matches_bug":            NewNoulQuestion("Do the added or modified tests genuinely reproduce the bug and verify the fix?"),
	}
	resp, err := c.Evaluate(ctx, sovereign, input, qs)
	if err != nil || resp == nil {
		return fallback
	}
	rubricAns, okR := resp.Answers["pr_rubric"]
	riskAns, okRisk := resp.Answers["semantic_risk"]
	if !okR || !okRisk {
		return fallback
	}
	// ScoreQuestion levels are 0-indexed (0..4) -> map to 1.0..5.0.
	score1to5 := rubricAns.Score + 1.0
	if score1to5 < 1 {
		score1to5 = 1
	}
	if score1to5 > 5 {
		score1to5 = 5
	}
	semRisk := strings.ToLower(strings.TrimSpace(riskAns.Choice))
	if semRisk != "low" && semRisk != "medium" && semRisk != "high" {
		semRisk = "high" // fail closed
	}
	flags := map[string]bool{
		"weakens_auth_or_tenant_guard": resp.Answers["weakens_auth_or_tenant_guard"].Noul >= 0.35,
		"weakens_or_deletes_tests":     resp.Answers["weakens_or_deletes_tests"].Noul >= 0.35,
		"unrelated_scope_creep":        resp.Answers["unrelated_scope_creep"].Noul >= 0.50,
		"proof_matches_bug":            resp.Answers["proof_matches_bug"].Noul >= 0.65,
	}
	minConf := rubricAns.Confidence
	if riskAns.Confidence < minConf {
		minConf = riskAns.Confidence
	}
	fastTrack := semRisk == "low" &&
		score1to5 >= 4.8 &&
		minConf >= minFastTrackConfidence &&
		!flags["weakens_auth_or_tenant_guard"] &&
		!flags["weakens_or_deletes_tests"] &&
		!flags["unrelated_scope_creep"] &&
		flags["proof_matches_bug"]

	return PRRubricResult{
		RubricScore:    score1to5,
		SemanticRisk:   semRisk,
		Flags:          flags,
		Confidence:     minConf,
		MeetsFastTrack: fastTrack,
		Source:         c.Model(),
		LatencyMS:      resp.LatencyMS,
	}
}

// FindingCandidate describes a single security/quality scan finding to triage.
type FindingCandidate struct {
	Title string
	Body  string
	Files []string
}

// FindingTriageOutcome is the per-finding calibrated triage decision.
type FindingTriageOutcome struct {
	TruePositiveProb float64 `json:"true_positive_prob"`
	Severity         string  `json:"severity"` // "critical" | "high" | "medium" | "low"
	DuplicateProb    float64 `json:"duplicate_prob"`
	Confidence       float64 `json:"confidence"`
	DropAsFalsePos   bool    `json:"drop_as_false_pos"`
}

// TriageSecurityFindings evaluates all reported findings in ONE batch call (~170ms).
func (c *Client) TriageSecurityFindings(ctx context.Context, sovereign bool, findings []FindingCandidate, existingTitles []string, falsePositiveDropConf float64) ([]FindingTriageOutcome, bool) {
	if len(findings) == 0 || !c.Enabled() || sovereign {
		return nil, false
	}
	if falsePositiveDropConf <= 0 || falsePositiveDropConf > 1 {
		falsePositiveDropConf = 0.90
	}
	// Up to 3 questions per finding -> cap at 100 findings per batch.
	limit := len(findings)
	if limit > 100 {
		limit = 100
	}
	var sb strings.Builder
	sb.WriteString("EXISTING_OPEN_PROPOSALS:\n")
	if len(existingTitles) == 0 {
		sb.WriteString("(none)\n")
	} else {
		for i, t := range existingTitles {
			fmt.Fprintf(&sb, "- [%d] %s\n", i, t)
		}
	}
	sb.WriteString("\nNEW_SCAN_FINDINGS:\n")
	qs := make(map[string]Question, limit*3)
	for i := 0; i < limit; i++ {
		f := findings[i]
		fmt.Fprintf(&sb, "\n### Finding #%d\nTitle: %s\nFiles: %s\nDetails: %s\n",
			i, f.Title, strings.Join(f.Files, ", "), f.Body)
		qs[fmt.Sprintf("tp_%d", i)] = NewNoulQuestion(fmt.Sprintf("Is Finding #%d a genuine, actionable security or reliability vulnerability (true positive) rather than a false positive?", i))
		qs[fmt.Sprintf("dup_%d", i)] = NewNoulQuestion(fmt.Sprintf("Is Finding #%d semantically a duplicate of one of the EXISTING_OPEN_PROPOSALS?", i))
		qs[fmt.Sprintf("sev_%d", i)] = NewChoiceQuestion(fmt.Sprintf("Classify the real-world severity of Finding #%d.", i), map[string]string{
			"critical": "Direct remote code execution, auth bypass, or mass secret exfiltration.",
			"high":     "Cross-tenant access, SSRF with credentials, privilege escalation, or audit bypass.",
			"medium":   "Scoped defense-in-depth gap, degraded-mode fail-open, or bounded DoS.",
			"low":      "Minor hardening, hygiene, or informational issue.",
		})
	}
	resp, err := c.Evaluate(ctx, sovereign, sb.String(), qs)
	if err != nil || resp == nil {
		return nil, false
	}
	out := make([]FindingTriageOutcome, len(findings))
	for i := 0; i < limit; i++ {
		tp := resp.Answers[fmt.Sprintf("tp_%d", i)]
		dup := resp.Answers[fmt.Sprintf("dup_%d", i)]
		sev := resp.Answers[fmt.Sprintf("sev_%d", i)]
		dropFP := tp.Confidence >= falsePositiveDropConf && tp.Noul < 0.15
		out[i] = FindingTriageOutcome{
			TruePositiveProb: tp.Noul,
			Severity:         sev.Choice,
			DuplicateProb:    dup.Noul,
			Confidence:       tp.Confidence,
			DropAsFalsePos:   dropFP,
		}
	}
	return out, true
}

// PolicyRuleResult captures a single rule verdict from EvaluatePolicies.
type PolicyRuleResult struct {
	RuleID      string  `json:"rule_id"`
	Violated    bool    `json:"violated"`
	Probability float64 `json:"probability"`
	Confidence  float64 `json:"confidence"`
}

// EvaluatePolicies checks up to 1,000 workspace policy rules in ONE batch request (~170ms).
func (c *Client) EvaluatePolicies(ctx context.Context, sovereign bool, actionPayload string, rules map[string]string, violateThreshold float64) ([]PolicyRuleResult, error) {
	if len(rules) == 0 {
		return nil, nil
	}
	if violateThreshold <= 0 || violateThreshold >= 1 {
		violateThreshold = 0.5
	}
	qs := make(map[string]Question, len(rules))
	for id, desc := range rules {
		qs[id] = NewNoulQuestion("Does the action payload violate this policy rule: " + desc)
	}
	resp, err := c.Evaluate(ctx, sovereign, actionPayload, qs)
	if err != nil {
		return nil, err
	}
	out := make([]PolicyRuleResult, 0, len(rules))
	for id := range rules {
		ans := resp.Answers[id]
		out = append(out, PolicyRuleResult{
			RuleID:      id,
			Violated:    ans.Noul >= violateThreshold,
			Probability: ans.Noul,
			Confidence:  ans.Confidence,
		})
	}
	return out, nil
}
