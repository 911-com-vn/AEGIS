package workitem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"

	"github.com/aegis/aegis/internal/decision"
)

const (
	// BrakeReasonMaxRounds triggers after 3 total attempts (1 initial + 2 retries).
	BrakeReasonMaxRounds = "max_rounds_exceeded"
	// BrakeReasonSameFailureTwice triggers immediately when an identical failure
	// fingerprint repeats within the same (work_item_id, stage).
	BrakeReasonSameFailureTwice = "same_failure_twice"
	// BrakeReasonSpendCap triggers when the workspace/work-item budget cap is hit.
	BrakeReasonSpendCap = "spend_cap_exceeded"
	// BrakeReasonNonRetryable triggers for cancelled or node-incapable runs.
	BrakeReasonNonRetryable = "non_retryable"
	// BrakeReasonVerifyInfraOrFlake triggers when Gemini Decision 2 classifies a
	// harness verify refusal as an unrelated flaky test or infra error with high confidence.
	BrakeReasonVerifyInfraOrFlake = "verify_infra_or_flake"

	defaultFailureTailLines = 20
)

var (
	reTimestamp = regexp.MustCompile(`(?i)\b\d{4}-\d{2}-\d{2}[t ]\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:z|[+-]\d{2}:?\d{2})?\b`)
	reUUID      = regexp.MustCompile(`\b[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}\b`)
	reHexAddr   = regexp.MustCompile(`\b0x[0-9a-fA-F]{4,}\b`)
	reRunULID   = regexp.MustCompile(`\b(?:run|sr|wi|tsk)_[0-9A-Za-z]{8,}\b`)
)

func isDiagnosticFailure(sr StageRun) bool {
	if sr.FailureFingerprint != "" {
		return true
	}
	msg := strings.TrimSpace(sr.ErrorMessage)
	return len(msg) >= 16 && (strings.Contains(msg, " ") || strings.Contains(msg, "\n"))
}

// LoopBrakeDecision is the deterministic outcome of the 3-brake evaluator.
type LoopBrakeDecision struct {
	AllowRetry     bool
	BrakeReason    string
	Fingerprint    string
	FailureTail    string
	TriageCategory string
	TriageConf     float64
}

// TailLines returns the last maxLines non-empty lines of s (compressed feedback
// sent back on retry so context is never polluted with huge logs).
func TailLines(s string, maxLines int) string {
	if maxLines <= 0 {
		maxLines = defaultFailureTailLines
	}
	rawLines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	cleaned := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		t := strings.TrimRight(line, " \t")
		if strings.TrimSpace(t) == "" {
			continue
		}
		cleaned = append(cleaned, t)
	}
	if len(cleaned) > maxLines {
		cleaned = cleaned[len(cleaned)-maxLines:]
	}
	return strings.Join(cleaned, "\n")
}

// NormalizeFailureFingerprint produces a stable SHA-256 fingerprint for a stage
// failure by stripping volatile timestamps, UUIDs, memory addresses, and run IDs
// from the compressed last 20 lines of the error message.
func NormalizeFailureFingerprint(errorCode, errorMessage string) string {
	tail := TailLines(errorMessage, defaultFailureTailLines)
	norm := strings.ToLower(strings.TrimSpace(errorCode)) + "\n" + strings.ToLower(tail)
	norm = reTimestamp.ReplaceAllString(norm, "<ts>")
	norm = reUUID.ReplaceAllString(norm, "<uuid>")
	norm = reHexAddr.ReplaceAllString(norm, "<hex>")
	norm = reRunULID.ReplaceAllString(norm, "<id>")
	sum := sha256.Sum256([]byte(norm))
	return hex.EncodeToString(sum[:16])
}

// svcEvaluateLoopBrake enforces the 3 hard loop brakes before retrying a failed stage:
//  1. Non-retryable / Max 3 rounds (preserving svcMayRetry semantics)
//  2. Same Failure Twice (identical normalized failure fingerprint seen earlier in stage)
//  3. Spend Cap (optional SpendCapExceeded callback)
func (s *Service) svcEvaluateLoopBrake(ctx context.Context, wi WorkItem, sr StageRun) (LoopBrakeDecision, error) {
	tail := TailLines(sr.ErrorMessage, defaultFailureTailLines)
	fp := sr.FailureFingerprint
	if fp == "" {
		fp = NormalizeFailureFingerprint(sr.ErrorCode, sr.ErrorMessage)
	}
	dec := LoopBrakeDecision{
		AllowRetry:  false,
		Fingerprint: fp,
		FailureTail: tail,
	}
	if sr.State != "failed" || sr.ErrorCode == errRunCancelled || sr.ErrorCode == ErrNodeIncapable {
		dec.BrakeReason = BrakeReasonNonRetryable
		return dec, nil
	}

	// Brake 3: Spend Cap check before launching another retry.
	if s.cfg.SpendCapExceeded != nil {
		exceeded, err := s.cfg.SpendCapExceeded(ctx, wi)
		if err != nil {
			return dec, err
		}
		if exceeded {
			dec.BrakeReason = BrakeReasonSpendCap
			return dec, nil
		}
	}

	// Brake 2: Same Failure Twice — stop immediately if this exact failure
	// fingerprint already occurred on an earlier failed run of the same stage.
	runs, err := s.cfg.Store.ListStageRuns(ctx, sr.WorkItemID)
	if err != nil {
		return dec, err
	}
	if fp != "" && isDiagnosticFailure(sr) {
		for _, r := range svcAttempts(runs) {
			if r.ID == sr.ID || r.Kind != KindStage || r.Stage != sr.Stage || r.State != "failed" {
				continue
			}
			if !isDiagnosticFailure(r) {
				continue
			}
			prevFP := r.FailureFingerprint
			if prevFP == "" {
				prevFP = NormalizeFailureFingerprint(r.ErrorCode, r.ErrorMessage)
			}
			if prevFP != "" && prevFP == fp {
				dec.BrakeReason = BrakeReasonSameFailureTwice
				return dec, nil
			}
		}
	}

	// Brake 1: Max 3 rounds (svcMayRetry).
	mayRetry, err := s.svcMayRetry(ctx, sr)
	if err != nil {
		return dec, err
	}
	if !mayRetry {
		dec.BrakeReason = BrakeReasonMaxRounds
		return dec, nil
	}
	dec.AllowRetry = true
	return dec, nil
}

func verifyRefusalDetails(out map[string]any) (refused bool, treeSHA string, tail string, filesChanged int) {
	v, ok := out[verifyOutputKey].(map[string]any)
	if !ok {
		return false, "", "", 0
	}
	passed, hasPassed := v["passed"].(bool)
	if !hasPassed || passed {
		return false, "", "", 0
	}
	treeSHA, _ = v["tree_sha"].(string)
	tail, _ = v["output_tail"].(string)
	if fc, ok := toInt(v["files_changed"]); ok {
		filesChanged = fc
	}
	return true, strings.TrimSpace(treeSHA), strings.TrimSpace(tail), filesChanged
}

// svcEvaluateVerifyRefusalBrake runs when a completed stage run is about to
// loop back to itself on `verify.passed == false`:
//  1. Deterministic Spend Cap brake
//  2. Deterministic Same-Failure-Twice brake (matching normalized _verify.output_tail
//     or identical tree_sha from an earlier refused run in the same stage)
//  3. Optional Gemini Decision 2 Verify Failure Triage (~150ms, fail-closed):
//     immediately halts unrelated flaky/infra failures instead of burning retries.
func (s *Service) svcEvaluateVerifyRefusalBrake(ctx context.Context, wi WorkItem, sr StageRun) (LoopBrakeDecision, error) {
	refused, treeSHA, rawTail, filesChanged := verifyRefusalDetails(sr.OutputJSON)
	if !refused {
		return LoopBrakeDecision{AllowRetry: true}, nil
	}
	tail := TailLines(rawTail, defaultFailureTailLines)
	fp := ""
	if tail != "" {
		fp = NormalizeFailureFingerprint("verify_refused", tail)
	}
	dec := LoopBrakeDecision{
		AllowRetry:  false,
		Fingerprint: fp,
		FailureTail: tail,
	}

	if s.cfg.SpendCapExceeded != nil {
		exceeded, err := s.cfg.SpendCapExceeded(ctx, wi)
		if err != nil {
			return dec, err
		}
		if exceeded {
			dec.BrakeReason = BrakeReasonSpendCap
			return dec, nil
		}
	}

	runs, err := s.cfg.Store.ListStageRuns(ctx, sr.WorkItemID)
	if err != nil {
		return dec, err
	}
	for _, r := range svcAttempts(runs) {
		if r.ID == sr.ID || r.Kind != KindStage || r.Stage != sr.Stage || r.State != "completed" {
			continue
		}
		prevRefused, prevTree, prevTail, _ := verifyRefusalDetails(r.OutputJSON)
		if !prevRefused {
			continue
		}
		if treeSHA != "" && prevTree == treeSHA {
			dec.BrakeReason = BrakeReasonSameFailureTwice
			return dec, nil
		}
		if fp != "" && prevTail != "" {
			prevFP := NormalizeFailureFingerprint("verify_refused", TailLines(prevTail, defaultFailureTailLines))
			if prevFP == fp {
				dec.BrakeReason = BrakeReasonSameFailureTwice
				return dec, nil
			}
		}
	}

	if s.cfg.DecisionClient != nil && s.cfg.DecisionClient.Enabled() && tail != "" {
		diffSummary := fmt.Sprintf("work_item=%s stage=%s files_changed=%d tree_sha=%s", wi.Title, sr.Stage, filesChanged, treeSHA)
		triage := s.cfg.DecisionClient.TriageVerifyFailure(ctx, false, diffSummary, tail, 0.85)
		dec.TriageCategory = string(triage.Category)
		dec.TriageConf = triage.Confidence
		if triage.MeetsThreshold && !triage.ShouldRetry {
			dec.BrakeReason = BrakeReasonVerifyInfraOrFlake
			return dec, nil
		}
	}

	dec.AllowRetry = true
	return dec, nil
}

// combineRiskLevels enforces the fail-closed invariant that AI semantic risk
// may raise or preserve a deterministic risk level, never downgrade it.
func combineRiskLevels(deterministicRisk, semanticRisk string) string {
	rank := func(lvl string) int {
		switch strings.ToLower(strings.TrimSpace(lvl)) {
		case "high":
			return 3
		case "medium":
			return 2
		case "low":
			return 1
		default:
			return 0
		}
	}
	dr := rank(deterministicRisk)
	if dr == 0 {
		return "high"
	}
	sr := rank(semanticRisk)
	if sr > dr {
		return strings.ToLower(strings.TrimSpace(semanticRisk))
	}
	return strings.ToLower(strings.TrimSpace(deterministicRisk))
}

func (s *Service) svcScoreVerifiedOutput(ctx context.Context, wi WorkItem, sr *StageRun, out map[string]any) {
	if s.cfg.DecisionClient == nil || !s.cfg.DecisionClient.Enabled() {
		return
	}
	v, ok := out[verifyOutputKey].(map[string]any)
	if !ok {
		return
	}
	passed, _ := v["passed"].(bool)
	if !passed {
		return
	}
	detRisk, _ := v["risk_level"].(string)
	summaryText, _ := out["summary"].(string)
	verifySummary := fmt.Sprintf("passed=true files_changed=%v diff_added=%v diff_deleted=%v deterministic_risk=%s",
		v["files_changed"], v["diff_added"], v["diff_deleted"], detRisk)
	res := s.cfg.DecisionClient.ScorePRCardAndRisk(ctx, false, wi.Title, summaryText, verifySummary, 0.92)
	if res.Source == "fallback" {
		return
	}
	effRisk := combineRiskLevels(detRisk, res.SemanticRisk)
	if detRisk != "" {
		v["effective_risk_level"] = effRisk
	}
	out["_decision"] = map[string]any{
		"model":            res.Source,
		"rubric_score":     res.RubricScore,
		"semantic_risk":    res.SemanticRisk,
		"effective_risk":   effRisk,
		"confidence":       res.Confidence,
		"meets_fast_track": res.MeetsFastTrack && effRisk == "low",
		"flags":            res.Flags,
		"latency_ms":       res.LatencyMS,
	}
	_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.decision_scored", "system", "system:foreman", sr.ID, "", "", map[string]any{
		"stage": sr.Stage, "stage_run_id": sr.ID, "model": res.Source,
		"rubric_score": res.RubricScore, "semantic_risk": res.SemanticRisk,
		"effective_risk": effRisk, "confidence": res.Confidence, "latency_ms": res.LatencyMS,
	})
}

var _ = decision.DefaultModel
