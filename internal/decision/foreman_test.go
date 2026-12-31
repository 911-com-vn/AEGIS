package decision

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newMockDecisionClient(t *testing.T, handler http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return NewClient(Config{
		Enabled:       true,
		Provider:      "gemini",
		APIKey:        "test-api-key",
		Model:         DefaultModel,
		Endpoint:      srv.URL,
		Timeout:       2 * time.Second,
		AllowLoopback: true,
		HTTPClient:    srv.Client(),
	})
}

func TestRouteForemanTransition_MatchFallbackSovereignAndRedaction(t *testing.T) {
	var seenInput string
	calls := 0
	cli := newMockDecisionClient(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		var req CreateDecisionRequest
		_ = json.Unmarshal(raw, &req)
		seenInput, _ = req.Input.(string)

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"next_edge":      {Type: QuestionTypeChoice, Choice: "edge_0", Confidence: 0.96},
				"clear_decision": {Type: QuestionTypeNoul, Noul: 0.94, Confidence: 0.95},
			},
			Usage: Usage{TotalInputTokens: 210},
		})
	})

	cands := []ForemanEdgeCandidate{
		{Index: 0, Target: "end", When: "The review approved the change."},
		{Index: 1, Target: "fix", When: "The review requested changes."},
	}

	// Sovereign MUST never make outbound call.
	sov := cli.RouteForemanTransition(context.Background(), true, "approved=true", cands, 0.90)
	if sov.Matched || sov.Source != "fallback" || calls != 0 {
		t.Fatalf("sovereign should fallback without HTTP call: %+v calls=%d", sov, calls)
	}

	// Normal match + secret redaction.
	res := cli.RouteForemanTransition(context.Background(), false, "approved=true token=ghp_1234567890abcdefghij1234567890abcd", cands, 0.90)
	if !res.Matched || res.Target != "end" || res.EdgeIndex != 0 || res.Source != DefaultModel {
		t.Fatalf("expected edge_0 -> end match, got %+v", res)
	}
	if strings.Contains(seenInput, "ghp_1234567890") {
		t.Fatalf("expected secret redaction before outbound call, got %q", seenInput)
	}

	// Low confidence -> must NOT match (falls back to Foreman container).
	lowCli := newMockDecisionClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"next_edge":      {Type: QuestionTypeChoice, Choice: "edge_0", Confidence: 0.72},
				"clear_decision": {Type: QuestionTypeNoul, Noul: 0.95, Confidence: 0.95},
			},
		})
	})
	low := lowCli.RouteForemanTransition(context.Background(), false, "ambiguous summary", cands, 0.90)
	if low.Matched {
		t.Fatalf("low confidence must not match fast-path: %+v", low)
	}

	// HTTP 500 -> fail-closed fallback.
	errCli := newMockDecisionClient(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	errRes := errCli.RouteForemanTransition(context.Background(), false, "approved=true", cands, 0.90)
	if errRes.Matched || errRes.Source != "fallback" {
		t.Fatalf("HTTP 500 must fallback cleanly: %+v", errRes)
	}
}

func TestEvaluateGateWhen_FailClosedBoundaries(t *testing.T) {
	// Confident skip requires noul < 0.10 AND confidence >= 0.95.
	skipCli := newMockDecisionClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"open_gate": {Type: QuestionTypeNoul, Noul: 0.04, Confidence: 0.97},
			},
		})
	})
	skip := skipCli.EvaluateGateWhen(context.Background(), false, "docs only", "sec-gate", "touches auth or billing", 0.95)
	if !skip.Decided || !skip.ConfidentSkip || skip.ShouldOpen {
		t.Fatalf("expected confident skip, got %+v", skip)
	}

	// Borderline probability (0.18) MUST NOT skip (fail-closed -> Decided=false, ShouldOpen=true).
	ambigCli := newMockDecisionClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"open_gate": {Type: QuestionTypeNoul, Noul: 0.18, Confidence: 0.96},
			},
		})
	})
	ambig := ambigCli.EvaluateGateWhen(context.Background(), false, "unclear diff", "sec-gate", "touches auth", 0.95)
	if ambig.ConfidentSkip || !ambig.ShouldOpen || ambig.Decided {
		t.Fatalf("ambiguous probability must fail closed (no skip): %+v", ambig)
	}

	// Confident open.
	openCli := newMockDecisionClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"open_gate": {Type: QuestionTypeNoul, Noul: 0.89, Confidence: 0.92},
			},
		})
	})
	open := openCli.EvaluateGateWhen(context.Background(), false, "edited auth middleware", "sec-gate", "touches auth", 0.95)
	if !open.Decided || !open.ShouldOpen || open.ConfidentSkip {
		t.Fatalf("expected confident open, got %+v", open)
	}

	// Sovereign -> never skips.
	sov := skipCli.EvaluateGateWhen(context.Background(), true, "docs only", "sec-gate", "touches auth", 0.95)
	if sov.Decided || sov.ConfidentSkip || !sov.ShouldOpen {
		t.Fatalf("sovereign must fallback fail-closed: %+v", sov)
	}
}

func TestScorePRCardAndRisk_CalibratedFastTrackThreshold(t *testing.T) {
	// Real-world Decision 2 distribution: 5-level score has conf=0.68 (split 4/5 vs 5/5)
	// with expected score 4.45/5, while semantic_risk=low (0.95) and all 4 guards >= 0.94.
	cli := newMockDecisionClient(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"pr_rubric":                    {Type: QuestionTypeScore, Score: 3.45, Confidence: 0.68},
				"semantic_risk":                {Type: QuestionTypeChoice, Choice: "low", Confidence: 0.95},
				"weakens_auth_or_tenant_guard": {Type: QuestionTypeNoul, Noul: 0.01, Confidence: 0.99},
				"weakens_or_deletes_tests":     {Type: QuestionTypeNoul, Noul: 0.02, Confidence: 0.98},
				"unrelated_scope_creep":        {Type: QuestionTypeNoul, Noul: 0.04, Confidence: 0.96},
				"proof_matches_bug":            {Type: QuestionTypeNoul, Noul: 0.94, Confidence: 0.94},
			},
		})
	})
	res := cli.ScorePRCardAndRisk(context.Background(), false, "Fix typo in README", "diff", "passed=true", 0.92)
	if !res.MeetsFastTrack {
		t.Fatalf("expected calibrated fast-track on low-risk 4.45/5 change with >=0.94 guard conf, got %+v", res)
	}
}
