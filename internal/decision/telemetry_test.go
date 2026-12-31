package decision

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestTelemetryPerEvaluatorAndObserver(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"q": {Type: QuestionTypeNoul, Noul: 0.85, Confidence: 0.90},
			},
			Usage: Usage{TotalInputTokens: 20_000},
		})
	}))
	defer srv.Close()

	cli := NewClient(Config{
		Enabled:       true,
		Provider:      "gemini",
		Model:         DefaultModel,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		Timeout:       2 * time.Second,
		AllowLoopback: true,
	})

	type obsEvent struct {
		evaluator string
		outcome   string
		tokens    int
	}
	var mu sync.Mutex
	var events []obsEvent
	cli.SetObserver(func(evaluator, outcome string, _ time.Duration, inputTokens int) {
		mu.Lock()
		events = append(events, obsEvent{evaluator: evaluator, outcome: outcome, tokens: inputTokens})
		mu.Unlock()
	})

	// 1. Successful named evaluation
	if _, err := cli.EvaluateNamed(context.Background(), "foreman_route", false, "stage ok", map[string]Question{"q": NewNoulQuestion("ok?")}); err != nil {
		t.Fatalf("EvaluateNamed failed: %v", err)
	}
	// 2. Sovereign blocked evaluation (both direct EvaluateNamed and early-return evaluator)
	if _, err := cli.EvaluateNamed(context.Background(), "injection_guard", true, "untrusted", map[string]Question{"q": NewNoulQuestion("ok?")}); err == nil {
		t.Fatalf("expected sovereign error")
	}
	if _, err := cli.JudgeRubric(context.Background(), true, "r", "t", map[string]string{"pass": "p", "fail": "f"}); err == nil {
		t.Fatalf("expected sovereign error on JudgeRubric")
	}

	stats := cli.SnapshotStats()
	if !stats.Enabled || stats.Model != DefaultModel || stats.Provider != "gemini" {
		t.Fatalf("unexpected header stats: %+v", stats)
	}
	if stats.Requests != 1 || stats.Succeeded != 1 || stats.Fallbacks != 2 || stats.SovereignBlocked != 2 {
		t.Fatalf("unexpected counters: %+v", stats)
	}
	if stats.InputTokens != 20_000 || stats.EstimatedUSD <= 0 {
		t.Fatalf("expected tokens=20000 and positive USD, got %+v", stats)
	}
	if len(stats.ByEvaluator) != 3 {
		t.Fatalf("expected 3 evaluator rows, got %+v", stats.ByEvaluator)
	}
	if stats.ByEvaluator[0].Evaluator != "foreman_route" || stats.ByEvaluator[0].Succeeded != 1 {
		t.Fatalf("expected foreman_route first, got %+v", stats.ByEvaluator)
	}
	if stats.ByEvaluator[1].Evaluator != "eval_judge" || stats.ByEvaluator[1].SovereignBlocked != 1 {
		t.Fatalf("expected eval_judge second with sovereign_blocked=1, got %+v", stats.ByEvaluator)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(events) != 3 || events[0].evaluator != "foreman_route" || events[0].outcome != "ok" || events[0].tokens != 20_000 || events[1].outcome != "sovereign" || events[2].evaluator != "eval_judge" || events[2].outcome != "sovereign" {
		t.Fatalf("unexpected observer events: %+v", events)
	}
}
