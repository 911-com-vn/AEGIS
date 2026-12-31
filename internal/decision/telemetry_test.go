package decision

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestNormalizeEvaluatorNameZeroAlloc(t *testing.T) {
	allocs := testing.AllocsPerRun(100, func() {
		_ = normalizeEvaluatorName("foreman_route")
	})
	if allocs != 0 {
		t.Fatalf("expected 0 allocs for already-normalized name, got %v", allocs)
	}
}

func TestNormalizeEvaluatorNameNormalizesWhitespaceAndCase(t *testing.T) {
	cases := map[string]string{
		"":                    "generic",
		"   ":                 "generic",
		"foreman_route":       "foreman_route",
		"  Foreman_Route\t\n": "foreman_route",
		"INJECTION_GUARD":     "injection_guard",
		"\tEval Judge\r\n":    "eval judge",
	}
	for in, want := range cases {
		if got := normalizeEvaluatorName(in); got != want {
			t.Fatalf("normalizeEvaluatorName(%q) = %q, want %q", in, got, want)
		}
	}
	// The fast path must never diverge from TrimSpace(ToLower(name)).
	for _, in := range []string{"ÉVAL", " x ", "KELVIN", "Ω", "ß", " mixed Case "} {
		want := strings.TrimSpace(strings.ToLower(in))
		if want == "" {
			want = "generic"
		}
		if got := normalizeEvaluatorName(in); got != want {
			t.Fatalf("normalizeEvaluatorName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEvalCountersCardinalityCap(t *testing.T) {
	cli := NewClient(Config{})
	const total = 2 * maxTrackedEvaluators
	for i := 0; i < total; i++ {
		cli.getEvalCounters(fmt.Sprintf("eval_%03d", i)).requests.Add(1)
	}
	cli.getEvalCounters("eval_000").succeeded.Add(1)  // already tracked: keeps its own bucket
	cli.getEvalCounters("eval_late").succeeded.Add(1) // unseen after the cap: overflow bucket

	rows := cli.SnapshotStats().ByEvaluator
	if len(rows) != maxTrackedEvaluators+1 {
		t.Fatalf("expected %d evaluator rows (%d tracked + overflow), got %d", maxTrackedEvaluators+1, maxTrackedEvaluators, len(rows))
	}
	got := make(map[string]EvaluatorStats, len(rows))
	for _, row := range rows {
		got[row.Evaluator] = row
	}
	if _, ok := got["eval_late"]; ok {
		t.Fatalf("unseen evaluator created a new bucket past the cap: %+v", rows)
	}
	if got["eval_000"].Requests != 1 || got["eval_000"].Succeeded != 1 {
		t.Fatalf("tracked evaluator lost its own bucket: %+v", got["eval_000"])
	}
	other, ok := got["other"]
	if !ok || other.Requests != int64(total-maxTrackedEvaluators) || other.Succeeded != 1 {
		t.Fatalf("expected overflow bucket to aggregate %d requests and 1 success, got %+v", total-maxTrackedEvaluators, other)
	}
}
