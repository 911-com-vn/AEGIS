package workitem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"strings"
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
	AllowRetry  bool
	BrakeReason string
	Fingerprint string
	FailureTail string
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
