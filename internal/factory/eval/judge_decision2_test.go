package eval

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/decision"
)

type stubFallbackJudge struct {
	called int
	out    JudgeOutput
}

func (s *stubFallbackJudge) Call(context.Context, JudgeSpec, JudgePrompt) (JudgeOutput, error) {
	s.called++
	return s.out, nil
}

func TestDecision2JudgeCallerFastPathAndFallbacks(t *testing.T) {
	var d2Calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d2Calls++
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"classification": {Type: decision.QuestionTypeChoice, Choice: "good", Confidence: 0.96},
			},
			Usage: decision.Usage{TotalInputTokens: 4000},
		})
	}))
	defer srv.Close()

	cli := decision.NewClient(decision.Config{
		Enabled:       true,
		Provider:      "gemini",
		Model:         decision.DefaultModel,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		Timeout:       2 * time.Second,
		AllowLoopback: true,
	})

	sc := &CompiledScorer{
		Slug:         "quality",
		Rubric:       "Grade code quality",
		PassingScore: 0.8,
		Labels: []Label{
			{Value: "good", Score: 1.0, Description: "Clean and tested"},
			{Value: "bad", Score: 0.0, Description: "Broken"},
		},
	}
	prompt := BuildJudgePrompt(sc, "worker output transcript")
	if len(prompt.Labels) != 2 || prompt.Rubric != "Grade code quality" {
		t.Fatalf("expected BuildJudgePrompt to populate Rubric and Labels, got %+v", prompt)
	}

	fb := &stubFallbackJudge{out: JudgeOutput{Classification: "bad", Reasoning: "fallback"}}
	caller := &Decision2JudgeCaller{Client: cli, Fallback: fb}

	// Normal cloud path uses Decision 2 directly (zero fallback calls, zero output tokens).
	out, err := caller.Call(context.Background(), JudgeSpec{Residency: "any"}, prompt)
	if err != nil {
		t.Fatalf("Decision2JudgeCaller failed: %v", err)
	}
	if out.Classification != "good" || out.OutputTokens != 0 || d2Calls != 1 || fb.called != 0 {
		t.Fatalf("unexpected output=%+v d2Calls=%d fbCalls=%d", out, d2Calls, fb.called)
	}

	// Local residency MUST bypass Decision 2 and delegate to Fallback.
	outLocal, err := caller.Call(context.Background(), JudgeSpec{Residency: "local"}, prompt)
	if err != nil {
		t.Fatalf("local fallback failed: %v", err)
	}
	if outLocal.Classification != "bad" || d2Calls != 1 || fb.called != 1 {
		t.Fatalf("expected fallback on local residency, got out=%+v d2Calls=%d fbCalls=%d", outLocal, d2Calls, fb.called)
	}

	// Sovereign flag MUST bypass Decision 2 and delegate to Fallback.
	callerSov := &Decision2JudgeCaller{Client: cli, Sovereign: true, Fallback: fb}
	if _, err := callerSov.Call(context.Background(), JudgeSpec{Residency: "any"}, prompt); err != nil {
		t.Fatalf("sovereign fallback failed: %v", err)
	}
	if d2Calls != 1 || fb.called != 2 {
		t.Fatalf("expected fallback in sovereign mode, got d2Calls=%d fbCalls=%d", d2Calls, fb.called)
	}
}
