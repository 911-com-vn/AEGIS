package selfimprove

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/decision"
)

func TestProcessResultPreScreenRejectsBeforeBenchmarkBudget(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"addresses_failures": {Type: decision.QuestionTypeNoul, Noul: 0.70, Confidence: 0.90},
				"weakens_safety":     {Type: decision.QuestionTypeNoul, Noul: 0.91, Confidence: 0.95},
				"prompt_bloat":       {Type: decision.QuestionTypeNoul, Noul: 0.10, Confidence: 0.85},
			},
		})
	}))
	defer srv.Close()

	e, _, p := siRunningProposal(t, ModeConsole)
	bench := &siBenchmark{result: EvalResult{BaselineScore: 0.7, CandidateScore: 0.9, Coverage: 1.0, CoverageComplete: true}}
	e.Benchmark = bench
	e.Decision = decision.NewClient(decision.Config{
		Enabled:       true,
		Provider:      "gemini",
		Model:         decision.DefaultModel,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		Timeout:       2 * time.Second,
		AllowLoopback: true,
	})

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeConsole
	cfg.RegressionGate.Enabled = true

	got, err := e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID:  p.ID,
		Config:      cfg,
		Result:      siResult(),
		PrincipalID: "usr_1",
	})
	if err != nil {
		t.Fatalf("ProcessResult returned error: %v", err)
	}
	if got.Status != StatusFailed || !strings.Contains(got.FailureReason, "prescreen_rejected: weakens_safety_or_verification") {
		t.Fatalf("expected prescreen rejection, got status=%s reason=%q", got.Status, got.FailureReason)
	}
	if bench.calls != 0 {
		t.Fatalf("expected RegressionGate benchmark NOT to be called after prescreen reject, got %d calls", bench.calls)
	}
}

func TestProcessResultPreScreenBypassedInSovereignMode(t *testing.T) {
	var d2Calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		d2Calls++
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"addresses_failures": {Type: decision.QuestionTypeNoul, Noul: 0.01, Confidence: 0.99},
				"weakens_safety":     {Type: decision.QuestionTypeNoul, Noul: 0.99, Confidence: 0.99},
			},
		})
	}))
	defer srv.Close()

	e, _, p := siRunningProposal(t, ModeConsole)
	e.Sovereign = true
	e.Decision = decision.NewClient(decision.Config{
		Enabled:       true,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		AllowLoopback: true,
	})

	cfg := DefaultConfig()
	cfg.Enabled = true
	cfg.Mode = ModeConsole
	cfg.RegressionGate.Enabled = false

	got, err := e.ProcessResult(context.Background(), ProcessResultInput{
		ProposalID:  p.ID,
		Config:      cfg,
		Result:      siResult(),
		PrincipalID: "usr_1",
	})
	if err != nil {
		t.Fatalf("ProcessResult failed: %v", err)
	}
	if d2Calls != 0 {
		t.Fatalf("sovereign mode must never call external Decision 2, got %d calls", d2Calls)
	}
	if got.Status == StatusFailed && strings.Contains(got.FailureReason, "prescreen_rejected") {
		t.Fatalf("sovereign mode must not prescreen-reject: %+v", got)
	}
}
