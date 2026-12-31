package eval

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/aegis/aegis/internal/decision"
)

// Decision2JudgeCaller implements JudgeCaller backed by Google Gemini Decision 2
// (~170ms, zero output tokens, guaranteed valid scorer label). Respects local
// residency / sovereign workspaces by delegating to Fallback (typically
// HTTPJudgeCaller) whenever Decision 2 is disabled, local-only, or unavailable.
type Decision2JudgeCaller struct {
	Client    *decision.Client
	Sovereign bool
	Fallback  JudgeCaller
}

var _ JudgeCaller = (*Decision2JudgeCaller)(nil)

func (j *Decision2JudgeCaller) Call(ctx context.Context, spec JudgeSpec, prompt JudgePrompt) (JudgeOutput, error) {
	localOnly := j.Sovereign || strings.EqualFold(strings.TrimSpace(spec.Residency), "local")
	if j.Client == nil || !j.Client.Enabled() || localOnly || len(prompt.Labels) < 2 {
		if j.Fallback != nil {
			return j.Fallback.Call(ctx, spec, prompt)
		}
		return JudgeOutput{}, &JudgeError{Code: ErrCodeJudgeRouteUnavailable, Retryable: false}
	}
	res, err := j.Client.JudgeRubric(ctx, localOnly, prompt.Rubric, prompt.User, prompt.Labels)
	if err != nil {
		if j.Fallback != nil {
			return j.Fallback.Call(ctx, spec, prompt)
		}
		return JudgeOutput{}, &JudgeError{Code: ErrCodeJudgeProviderError, Retryable: true, Err: err}
	}
	reasoning := fmt.Sprintf("gemini-decision-2 confidence=%.3f latency=%dms", res.Confidence, res.LatencyMS)
	rawBytes, _ := json.Marshal(map[string]string{
		"classification": res.Classification,
		"reasoning":      reasoning,
	})
	// Gemini Decision 2 pricing: $0.10 / 1M input tokens, 0 output tokens.
	costTenths := int64(math.Ceil(float64(res.InputTokens) * 0.10 / 1e6 * 1000))
	return JudgeOutput{
		RawContent:     string(rawBytes),
		Classification: res.Classification,
		Reasoning:      reasoning,
		InputTokens:    res.InputTokens,
		OutputTokens:   0,
		CostTenths:     costTenths,
	}, nil
}
