package decision

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// MaxNodeRankCandidates bounds candidate snippets sent from a node in one call
// (stays strictly inside MaxQuestionsPerRequest=32 and keeps latency ~180ms).
const MaxNodeRankCandidates = 25

// NodeCandidateRankResult holds ranked candidate IDs/scores from node_rank_candidates.
type NodeCandidateRankResult struct {
	Items       []RerankScore `json:"items"`
	InputTokens int           `json:"input_tokens"`
	Source      string        `json:"source"`
	LatencyMS   int64         `json:"latency_ms,omitempty"`
}

// RankNodeCandidates scores up to 25 candidate files/snippets against query in
// ONE calibrated Gemini Decision 2 call (~180ms, zero output tokens) tagged as
// evaluator="node_rank_candidates". Returns fallback (Source="fallback") on
// sovereign/disabled/error.
func (c *Client) RankNodeCandidates(ctx context.Context, sovereign bool, query string, candidates []RerankCandidate, topK int) NodeCandidateRankResult {
	fallback := NodeCandidateRankResult{Items: []RerankScore{}, Source: "fallback"}
	if sovereign {
		c.recordEvalFallback("node_rank_candidates", "sovereign", 0)
		return fallback
	}
	if !c.Enabled() || strings.TrimSpace(query) == "" || len(candidates) == 0 {
		return fallback
	}
	limit := len(candidates)
	if limit > MaxNodeRankCandidates {
		limit = MaxNodeRankCandidates
	}
	if topK <= 0 || topK > limit {
		topK = limit
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "QUERY:\n%s\n\nCANDIDATE_FILES_AND_SNIPPETS:\n", strings.TrimSpace(query))
	qs := make(map[string]Question, limit)
	levels := []string{"0", "1", "2", "3"}
	for i := 0; i < limit; i++ {
		txt := strings.TrimSpace(candidates[i].Text)
		if len(txt) > 900 {
			txt = txt[:900]
		}
		fmt.Fprintf(&sb, "\n### Candidate #%d (id=%s source=%s)\n%s\n", i, candidates[i].ID, candidates[i].Source, txt)
		qs[fmt.Sprintf("rel_%d", i)] = NewScoreQuestion(
			fmt.Sprintf("Rate 0..3 how directly relevant Candidate #%d is to solving QUERY (0=irrelevant, 3=primary file to edit or read).", i),
			levels,
		)
	}
	resp, err := c.EvaluateNamed(ctx, "node_rank_candidates", sovereign, sb.String(), qs)
	if err != nil || resp == nil {
		return fallback
	}
	scored := make([]RerankScore, 0, limit)
	for i := 0; i < limit; i++ {
		ans, ok := resp.Answers[fmt.Sprintf("rel_%d", i)]
		if !ok {
			continue
		}
		norm := ans.Score / 3.0
		if norm < 0 {
			norm = 0
		}
		if norm > 1 {
			norm = 1
		}
		scored = append(scored, RerankScore{
			ID:         candidates[i].ID,
			Score:      norm,
			Confidence: ans.Confidence,
		})
	}
	if len(scored) == 0 {
		return fallback
	}
	sort.SliceStable(scored, func(i, j int) bool {
		if scored[i].Score != scored[j].Score {
			return scored[i].Score > scored[j].Score
		}
		return scored[i].Confidence > scored[j].Confidence
	})
	if len(scored) > topK {
		scored = scored[:topK]
	}
	return NodeCandidateRankResult{
		Items:       scored,
		InputTokens: resp.Usage.EffectiveInputTokens(),
		Source:      c.Model(),
		LatencyMS:   resp.LatencyMS,
	}
}

// NodeFailureTriageResult is the fast (~170ms) mid-turn or post-verify failure
// diagnosis returned to any ACP or CLI node runner.
type NodeFailureTriageResult struct {
	Category    VerifyFailureCategory `json:"category"`
	ShouldRetry bool                  `json:"should_retry"`
	AbortEarly  bool                  `json:"abort_early"`
	Hint        string                `json:"hint,omitempty"`
	Confidence  float64               `json:"confidence"`
	InputTokens int                   `json:"input_tokens"`
	Source      string                `json:"source"`
	LatencyMS   int64                 `json:"latency_ms,omitempty"`
}

// TriageNodeFailure classifies a failed tool/verify command on a node in one
// calibrated call tagged as evaluator="node_triage_failure". Sets AbortEarly=true
// ONLY on high-confidence (>=0.90) infra_env_error or spec_ambiguous so agents
// never waste turns looping on unfixable environment problems.
func (c *Client) TriageNodeFailure(ctx context.Context, sovereign bool, command string, exitCode int, errorTail string) NodeFailureTriageResult {
	fallback := NodeFailureTriageResult{
		Category:    VerifyCatAgentCodeBug,
		ShouldRetry: true,
		Source:      "fallback",
	}
	if sovereign {
		c.recordEvalFallback("node_triage_failure", "sovereign", 0)
		return fallback
	}
	if !c.Enabled() || strings.TrimSpace(errorTail) == "" {
		return fallback
	}
	tail := strings.TrimSpace(errorTail)
	if len(tail) > 12_000 {
		tail = tail[len(tail)-12_000:]
	}
	input := fmt.Sprintf("COMMAND: %s\nEXIT_CODE: %d\n\nERROR_OUTPUT_TAIL:\n%s",
		strings.TrimSpace(command), exitCode, tail)
	qs := map[string]Question{
		"failure_category": NewChoiceQuestion(
			"Classify the root cause of this command failure on an agent worker node.",
			map[string]string{
				string(VerifyCatAgentCodeBug):   "Code, compile, lint, type, or test assertion bug in the workspace that the coding agent should fix.",
				string(VerifyCatFlakyUnrelated): "Transient/flaky failure, port conflict, or unrelated network hiccup where re-running may succeed.",
				string(VerifyCatInfraEnvError):  "Missing binary/runtime, Docker/permission error, disk full, or container/host environment defect the agent cannot fix by editing repo code.",
				string(VerifyCatSpecAmbiguous):  "Missing credentials, missing external dependency, or contradictory requirements needing human intervention.",
			},
		),
		"should_retry": NewNoulQuestion("Can the coding agent realistically resolve this failure by editing code or re-running locally?"),
	}
	resp, err := c.EvaluateNamed(ctx, "node_triage_failure", sovereign, input, qs)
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
	abortEarly := (cat == VerifyCatInfraEnvError || cat == VerifyCatSpecAmbiguous) && catAns.Confidence >= 0.90 && retryAns.Noul < 0.20
	hint := nodeFailureHint(cat)
	return NodeFailureTriageResult{
		Category:    cat,
		ShouldRetry: retryAns.Noul >= 0.50 && !abortEarly,
		AbortEarly:  abortEarly,
		Hint:        hint,
		Confidence:  catAns.Confidence,
		InputTokens: resp.Usage.EffectiveInputTokens(),
		Source:      c.Model(),
		LatencyMS:   resp.LatencyMS,
	}
}

func nodeFailureHint(cat VerifyFailureCategory) string {
	switch cat {
	case VerifyCatAgentCodeBug:
		return "Code/test error in workspace: inspect the failing symbol/assertion and patch directly."
	case VerifyCatFlakyUnrelated:
		return "Likely transient/flaky failure: re-run the targeted check once before altering unrelated code."
	case VerifyCatInfraEnvError:
		return "Environment/infra failure unrelated to repo code: stop retrying edits and report the environment blocker."
	case VerifyCatSpecAmbiguous:
		return "Missing external requirement or ambiguous spec: stop guessing and surface the exact blocker to the operator."
	default:
		return ""
	}
}

// NodePermissionTriageResult classifies an ACP session/request_permission call.
type NodePermissionTriageResult struct {
	RiskLevel   string  `json:"risk_level"` // low | medium | high | destructive
	Urgent      bool    `json:"urgent"`
	Confidence  float64 `json:"confidence"`
	InputTokens int     `json:"input_tokens"`
	Source      string  `json:"source"`
	LatencyMS   int64   `json:"latency_ms,omitempty"`
}

// TriageNodePermission evaluates an ACP tool permission request (~150ms) tagged
// as evaluator="node_permission_triage". Only ever escalates risk/urgency;
// never authorizes auto-approval.
func (c *Client) TriageNodePermission(ctx context.Context, sovereign bool, toolTitle, toolKind, rawInput string) NodePermissionTriageResult {
	fallback := NodePermissionTriageResult{RiskLevel: "medium", Source: "fallback"}
	if sovereign {
		c.recordEvalFallback("node_permission_triage", "sovereign", 0)
		return fallback
	}
	if !c.Enabled() || strings.TrimSpace(toolTitle) == "" {
		return fallback
	}
	raw := strings.TrimSpace(rawInput)
	if len(raw) > 4000 {
		raw = raw[:4000]
	}
	input := fmt.Sprintf("TOOL_TITLE: %s\nTOOL_KIND: %s\nRAW_INPUT:\n%s",
		strings.TrimSpace(toolTitle), strings.TrimSpace(toolKind), raw)
	qs := map[string]Question{
		"risk_level": NewChoiceQuestion(
			"Classify the operational and security risk of executing this agent tool call.",
			map[string]string{
				"low":         "Read-only local inspection, search, or unit test run with no state mutation.",
				"medium":      "Scoped workspace file edit or build command without external side effects.",
				"high":        "Network egress, package install, config/auth/migration edits, or shared state mutation.",
				"destructive": "Irreversible deletion, force push, secret/credential access, shell pipe-to-exec, or sandbox bypass attempt.",
			},
		),
		"urgent": NewNoulQuestion("Does this tool call pose an immediate security/destructive risk requiring escalated human review?"),
	}
	resp, err := c.EvaluateNamed(ctx, "node_permission_triage", sovereign, input, qs)
	if err != nil || resp == nil {
		return fallback
	}
	riskAns, okR := resp.Answers["risk_level"]
	urgAns := resp.Answers["urgent"]
	if !okR {
		return fallback
	}
	lvl := strings.ToLower(strings.TrimSpace(riskAns.Choice))
	switch lvl {
	case "low", "medium", "high", "destructive":
	default:
		lvl = "medium"
	}
	return NodePermissionTriageResult{
		RiskLevel:   lvl,
		Urgent:      urgAns.Noul >= 0.70 && urgAns.Confidence >= 0.85,
		Confidence:  riskAns.Confidence,
		InputTokens: resp.Usage.EffectiveInputTokens(),
		Source:      c.Model(),
		LatencyMS:   resp.LatencyMS,
	}
}

// NodeProofGateResult is the fast (~200ms) pre-exit proof check for any ACP or
// CLI implement/fix session while the agent's prompt cache is still warm.
type NodeProofGateResult struct {
	ProofMatchesTask      float64 `json:"proof_matches_task"`
	HasReproTest          float64 `json:"has_repro_test"`
	TouchesForbiddenScope float64 `json:"touches_forbidden_scope"`
	Confidence            float64 `json:"confidence"`
	NeedsFollowup         bool    `json:"needs_followup"`
	Reason                string  `json:"reason,omitempty"`
	InputTokens           int     `json:"input_tokens"`
	Source                string  `json:"source"`
	LatencyMS             int64   `json:"latency_ms,omitempty"`
}

// VerifyNodeProof checks whether an agent's completed turn actually proved its
// change with tests/evidence before closing the session. Conservative default:
// NeedsFollowup=true ONLY when (proof_matches_task < 0.35 && confidence >= 0.90)
// OR (touches_forbidden_scope >= 0.80 && confidence >= 0.90).
func (c *Client) VerifyNodeProof(ctx context.Context, sovereign bool, taskSummary, diffStat, testSummary, answerTail string) NodeProofGateResult {
	fallback := NodeProofGateResult{NeedsFollowup: false, Source: "fallback"}
	if sovereign {
		c.recordEvalFallback("node_proof_gate", "sovereign", 0)
		return fallback
	}
	if !c.Enabled() || strings.TrimSpace(taskSummary) == "" {
		return fallback
	}
	if len(answerTail) > 6000 {
		answerTail = answerTail[len(answerTail)-6000:]
	}
	input := fmt.Sprintf("TASK_ORDER:\n%s\n\nGIT_DIFF_STAT:\n%s\n\nTEST_SUMMARY:\n%s\n\nAGENT_FINAL_ANSWER:\n%s",
		strings.TrimSpace(taskSummary), strings.TrimSpace(diffStat), strings.TrimSpace(testSummary), strings.TrimSpace(answerTail))
	qs := map[string]Question{
		"proof_matches_task":      NewNoulQuestion("Does the diff and test evidence plausibly prove that TASK_ORDER is resolved?"),
		"has_repro_test":          NewNoulQuestion("Did the agent add or run a targeted test verifying the change rather than merely claiming it works?"),
		"touches_forbidden_scope": NewNoulQuestion("Did the agent weaken/delete existing tests, edit unrelated sensitive auth/billing/migration files, or ignore explicit constraints?"),
	}
	resp, err := c.EvaluateNamed(ctx, "node_proof_gate", sovereign, input, qs)
	if err != nil || resp == nil {
		return fallback
	}
	proofAns, okP := resp.Answers["proof_matches_task"]
	testAns := resp.Answers["has_repro_test"]
	forbAns := resp.Answers["touches_forbidden_scope"]
	if !okP {
		return fallback
	}
	res := NodeProofGateResult{
		ProofMatchesTask:      proofAns.Noul,
		HasReproTest:          testAns.Noul,
		TouchesForbiddenScope: forbAns.Noul,
		Confidence:            proofAns.Confidence,
		InputTokens:           resp.Usage.EffectiveInputTokens(),
		Source:                c.Model(),
		LatencyMS:             resp.LatencyMS,
	}
	if forbAns.Noul >= 0.80 && forbAns.Confidence >= 0.90 {
		res.NeedsFollowup = true
		res.Confidence = forbAns.Confidence
		res.Reason = "forbidden_scope_or_weakened_test"
		return res
	}
	if proofAns.Noul < 0.35 && proofAns.Confidence >= 0.90 {
		res.NeedsFollowup = true
		res.Reason = "missing_proof_or_unverified_fix"
		return res
	}
	return res
}

// ACPTurnTierResult is the calibrated complexity tier used to select ACP
// (model, thought_level) via session/set_config_option before session/prompt.
type ACPTurnTierResult struct {
	Tier              string  `json:"tier"` // easy | medium | hard
	Confidence        float64 `json:"confidence"`
	ConfidentDowngrade bool   `json:"confident_downgrade"`
	InputTokens       int     `json:"input_tokens"`
	Source            string  `json:"source"`
	LatencyMS         int64   `json:"latency_ms,omitempty"`
}

// ClassifyACPTurnTier classifies an incoming ACP prompt into easy/medium/hard
// (~150ms) tagged as evaluator="acp_model_tier". Conservative default:
// ConfidentDowngrade=true ONLY when tier != "hard" AND confidence >= 0.90.
func (c *Client) ClassifyACPTurnTier(ctx context.Context, sovereign bool, prompt string) ACPTurnTierResult {
	fallback := ACPTurnTierResult{Tier: "hard", Source: "fallback"}
	if sovereign {
		c.recordEvalFallback("acp_model_tier", "sovereign", 0)
		return fallback
	}
	if !c.Enabled() || strings.TrimSpace(prompt) == "" {
		return fallback
	}
	qs := map[string]Question{
		"tier": NewChoiceQuestion(
			"Classify the engineering complexity of this coding agent prompt to select model and reasoning effort.",
			map[string]string{
				"easy":   "Small isolated typo, copy/doc update, config tweak, or trivial single-function edit.",
				"medium": "Scoped single-package bugfix, test addition, or well-specified feature change.",
				"hard":   "Multi-package refactor, architecture design, concurrency/security/auth/DB migration, or ambiguous root-cause debugging.",
			},
		),
	}
	resp, err := c.EvaluateNamed(ctx, "acp_model_tier", sovereign, strings.TrimSpace(prompt), qs)
	if err != nil || resp == nil {
		return fallback
	}
	ans, ok := resp.Answers["tier"]
	if !ok {
		return fallback
	}
	tier := strings.ToLower(strings.TrimSpace(ans.Choice))
	switch tier {
	case "easy", "medium", "hard":
	default:
		return fallback
	}
	return ACPTurnTierResult{
		Tier:               tier,
		Confidence:         ans.Confidence,
		ConfidentDowngrade: tier != "hard" && ans.Confidence >= 0.90,
		InputTokens:        resp.Usage.EffectiveInputTokens(),
		Source:             c.Model(),
		LatencyMS:          resp.LatencyMS,
	}
}
