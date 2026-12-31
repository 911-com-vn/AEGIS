package decision

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func newKnowMockClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(Config{
		Enabled: true, Provider: "gemini", APIKey: "test-key", Model: DefaultModel,
		Endpoint: srv.URL, Timeout: 2 * time.Second, AllowLoopback: true, HTTPClient: srv.Client(),
	})
}

func TestRerankSnippetsAndSelectRelevantItems(t *testing.T) {
	calls := 0
	cli := newKnowMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"rel_0": {Type: QuestionTypeScore, Score: 0.2, Confidence: 0.90},
				"rel_1": {Type: QuestionTypeScore, Score: 2.9, Confidence: 0.93},
				"rel_2": {Type: QuestionTypeScore, Score: 1.8, Confidence: 0.88},
			},
		})
	})

	cands := []RerankCandidate{
		{ID: "a", Text: "unrelated cooking recipe"},
		{ID: "b", Text: "NATS JetStream durable consumer setup"},
		{ID: "c", Text: "NATS connection retry notes"},
	}

	if _, ok := cli.RerankSnippets(context.Background(), true, "NATS JetStream", cands); ok || calls != 0 {
		t.Fatalf("sovereign must never call outbound API")
	}

	ids, ok := cli.SelectRelevantItems(context.Background(), false, "NATS JetStream", cands, 2, 0.35)
	if !ok || len(ids) != 2 || ids[0] != "b" || ids[1] != "c" {
		t.Fatalf("expected [b c], got ok=%v ids=%v", ok, ids)
	}
}

func TestNeedsGroundingSemantic_FailOpenOnUncertainty(t *testing.T) {
	skipCli := newKnowMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"needs_internal_kb": {Type: QuestionTypeNoul, Noul: 0.05, Confidence: 0.95},
			},
		})
	})
	needed, decided := skipCli.NeedsGroundingSemantic(context.Background(), false, "Convert a Go string slice to lowercase", "fast")
	if !decided || needed {
		t.Fatalf("expected confident skip (needed=false), got needed=%v decided=%v", needed, decided)
	}

	// Uncertain -> fail-open (still retrieve grounding).
	uncertainCli := newKnowMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"needs_internal_kb": {Type: QuestionTypeNoul, Noul: 0.30, Confidence: 0.70},
			},
		})
	})
	needed, _ = uncertainCli.NeedsGroundingSemantic(context.Background(), false, "Update factory billing quota", "slow")
	if !needed {
		t.Fatal("uncertain check must fail open to retrieve grounding")
	}
}

func TestCompareSemanticPairs_DedupAndContradiction(t *testing.T) {
	cli := newKnowMockClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"dup_0": {Type: QuestionTypeNoul, Noul: 0.94, Confidence: 0.96},
				"con_0": {Type: QuestionTypeNoul, Noul: 0.02, Confidence: 0.97},
				"dup_1": {Type: QuestionTypeNoul, Noul: 0.04, Confidence: 0.95},
				"con_1": {Type: QuestionTypeNoul, Noul: 0.91, Confidence: 0.92},
			},
		})
	})

	pairs := []SemanticPair{
		{ExistingID: "m1", CandidateID: "m2", ExistingText: "Use c:\\go\\bin\\go.exe", CandidateText: "Always invoke Go via c:\\go\\bin\\go.exe"},
		{ExistingID: "m1", CandidateID: "m3", ExistingText: "Never edit shipped migrations", CandidateText: "Edit 0005_init.sql in place"},
	}
	v, ok := cli.CompareSemanticPairs(context.Background(), false, pairs, 0.92)
	if !ok || len(v) != 2 || !v[0].Duplicate || !v[1].Contradicts {
		t.Fatalf("unexpected semantic pair verdicts: ok=%v v=%+v", ok, v)
	}
}
