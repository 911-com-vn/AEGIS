package lessons

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/decision"
)

func TestSelectRelevantLessons_PicksTopRelevantOrFallsBack(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"rel_0": {Type: decision.QuestionTypeScore, Score: 0.1, Confidence: 0.95},
				"rel_1": {Type: decision.QuestionTypeScore, Score: 2.9, Confidence: 0.96},
				"rel_2": {Type: decision.QuestionTypeScore, Score: 2.4, Confidence: 0.92},
			},
		})
	}))
	defer srv.Close()

	cli := decision.NewClient(decision.Config{
		Enabled: true, Provider: "gemini", APIKey: "k", Model: decision.DefaultModel,
		Endpoint: srv.URL, Timeout: 2 * time.Second, AllowLoopback: true, HTTPClient: srv.Client(),
	})

	all := []Lesson{
		{ID: "l1", Text: "Use Tailwind tokens for buttons"},
		{ID: "l2", Text: "Always pass --minWorkers=1 to Vitest"},
		{ID: "l3", Text: "Set asyncUtilTimeout in Vitest setup.ts"},
	}

	got := SelectRelevantLessons(context.Background(), cli, false, "Fix flaky Vitest test timeout", all, 2)
	if len(got) != 2 || got[0].ID != "l2" || got[1].ID != "l3" {
		t.Fatalf("expected [l2 l3], got %+v", got)
	}

	// Sovereign fallback returns first topK without calling API.
	sov := SelectRelevantLessons(context.Background(), cli, true, "Fix flaky Vitest test timeout", all, 2)
	if len(sov) != 2 || sov[0].ID != "l1" || sov[1].ID != "l2" {
		t.Fatalf("expected deterministic fallback [l1 l2], got %+v", sov)
	}
}
