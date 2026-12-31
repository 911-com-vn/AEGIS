package knowledge

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/decision"
)

func TestDecision2Reranker_PromotesRelevantAndFallsBackOnSovereign(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"rel_0": {Type: decision.QuestionTypeScore, Score: 0.1, Confidence: 0.95},
				"rel_1": {Type: decision.QuestionTypeScore, Score: 3.0, Confidence: 0.96},
			},
		})
	}))
	defer srv.Close()

	cli := decision.NewClient(decision.Config{
		Enabled: true, Provider: "gemini", APIKey: "k", Model: decision.DefaultModel,
		Endpoint: srv.URL, Timeout: 2 * time.Second, AllowLoopback: true, HTTPClient: srv.Client(),
	})

	docs := []ScoredSnippet{
		{Snippet: Snippet{Source: "noise.md", Text: "general intro"}, Score: 0.70},
		{Snippet: Snippet{Source: "exact.md", Text: "AEGIS approval CAS F20-F3"}, Score: 0.65},
	}

	r := &Decision2Reranker{Client: cli, Sovereign: false}
	got, err := r.Rerank(context.Background(), "How does approval CAS work?", docs, 2)
	if err != nil || len(got) != 2 || got[0].Source != "exact.md" {
		t.Fatalf("expected exact.md promoted to rank 0, got %+v err=%v", got, err)
	}

	// Sovereign -> preserves original weighted order without calling API.
	sov := &Decision2Reranker{Client: cli, Sovereign: true}
	gotSov, err := sov.Rerank(context.Background(), "How does approval CAS work?", docs, 2)
	if err != nil || gotSov[0].Source != "noise.md" {
		t.Fatalf("sovereign must keep original order, got %+v", gotSov)
	}
}
