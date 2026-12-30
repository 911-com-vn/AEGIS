package worker

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/aegis/aegis/internal/decision"
)

func TestDecision2PromptClassifierAndSovereignGuard(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"complexity": {Type: decision.QuestionTypeChoice, Choice: "hard", Confidence: 0.94},
			},
		})
	}))
	defer srv.Close()

	cli := decision.NewClient(decision.Config{
		Enabled:       true,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		AllowLoopback: true,
	})
	clf := &Decision2PromptClassifier{Client: cli}

	res := ClassifyPromptComplexity(context.Background(), "fix typo", false, clf)
	if res.Source != "llm" || res.Label != "hard" || res.Confidence < 0.9 {
		t.Fatalf("expected Decision 2 classification, got %+v", res)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 outbound call, got %d", hits.Load())
	}

	// Sovereign workspace must never hit Decision 2.
	sov := ClassifyPromptComplexity(context.Background(), "fix typo", true, clf)
	if sov.Source != "fallback" || sov.Label != "easy" {
		t.Fatalf("expected deterministic fallback for sovereign workspace, got %+v", sov)
	}
	if hits.Load() != 1 {
		t.Fatalf("sovereign workspace must not call Decision 2, hits=%d", hits.Load())
	}
}
