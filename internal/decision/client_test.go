package decision

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/aegis/aegis/internal/redact"
)

func TestEvaluateWireFormatRedactionAndStats(t *testing.T) {
	var receivedReq CreateDecisionRequest
	var receivedKey string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedKey = r.Header.Get("x-goog-api-key")
		if err := json.NewDecoder(r.Body).Decode(&receivedReq); err != nil {
			t.Errorf("decode request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"q_noul":   {Type: QuestionTypeNoul, Noul: 0.92, Confidence: 0.92},
				"q_choice": {Type: QuestionTypeChoice, Choice: "medium", Probabilities: map[string]float64{"low": 0.05, "medium": 0.90, "high": 0.05}, Confidence: 0.90},
				"q_score":  {Type: QuestionTypeScore, Score: 3.9, Probabilities: map[string]float64{"3": 0.1, "4": 0.9}, Confidence: 0.90},
			},
			Usage: Usage{TotalInputTokens: 10_000},
		})
	}))
	defer srv.Close()

	cli := NewClient(Config{
		Enabled:       true,
		Provider:      "gemini",
		Model:         DefaultModel,
		Endpoint:      srv.URL,
		APIKey:        "test-secret-key",
		Timeout:       2 * time.Second,
		AllowLoopback: true,
	})

	resp, err := cli.Evaluate(context.Background(), false,
		"diff with leaked token sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		map[string]Question{
			"q_noul":   NewNoulQuestion("Is this safe?"),
			"q_choice": NewChoiceQuestion("Pick risk", map[string]string{"low": "low", "medium": "med", "high": "high"}),
			"q_score":  NewScoreQuestion("Rate 1..5", []string{"1", "2", "3", "4", "5"}),
		},
	)
	if err != nil {
		t.Fatalf("Evaluate failed: %v", err)
	}
	if receivedKey != "test-secret-key" {
		t.Fatalf("expected x-goog-api-key header, got %q", receivedKey)
	}
	if receivedReq.Model != DefaultModel {
		t.Fatalf("expected model %q, got %q", DefaultModel, receivedReq.Model)
	}
	if s, _ := receivedReq.Input.(string); strings.Contains(s, "sk-ant-api03-") {
		t.Fatalf("secret leaked in decision input: %q", s)
	}
	if resp.Answers["q_choice"].Choice != "medium" || resp.EstimatedCostUS <= 0 {
		t.Fatalf("unexpected response: %+v", resp)
	}
	st := cli.SnapshotStats()
	if st.Requests != 1 || st.Succeeded != 1 || st.Fallbacks != 0 {
		t.Fatalf("unexpected stats: %+v", st)
	}
}

func TestSanitizeInputTruncatesAtRuneBoundary(t *testing.T) {
	multiByte := []struct {
		name string
		r    string
	}{
		{"vietnamese", "ệ"}, // 3 bytes
		{"cjk", "漢"},        // 3 bytes
		{"emoji", "🔒"},      // 4 bytes
	}

	for _, mb := range multiByte {
		// Place the rune so the maxInputChars byte limit falls `cut` bytes into it.
		for cut := 1; cut < len(mb.r); cut++ {
			t.Run(mb.name+"/cut"+string(rune('0'+cut)), func(t *testing.T) {
				input := strings.Repeat("a", maxInputChars-cut) + mb.r + strings.Repeat("b", 8)
				if len(input) <= maxInputChars {
					t.Fatalf("test setup: input must exceed maxInputChars (%d <= %d)", len(input), maxInputChars)
				}

				got, ok := sanitizeInput(input).(string)
				if !ok {
					t.Fatalf("sanitizeInput returned a non-string for a string input")
				}
				if !utf8.ValidString(got) {
					t.Fatalf("byte limit %d splits %q %d byte(s) in: sanitizeInput returned invalid UTF-8", maxInputChars, mb.r, cut)
				}
				if len(got) > maxInputChars {
					t.Fatalf("sanitizeInput returned %d bytes, want <= %d", len(got), maxInputChars)
				}
				want := strings.Repeat("a", maxInputChars-cut)
				if got != want {
					t.Fatalf("sanitizeInput kept %d bytes, want the %d-byte rune-safe prefix", len(got), len(want))
				}
			})
		}

		// A rune that ends exactly on the limit must be kept whole.
		t.Run(mb.name+"/aligned", func(t *testing.T) {
			input := strings.Repeat("a", maxInputChars-len(mb.r)) + mb.r + strings.Repeat("b", 8)
			got, _ := sanitizeInput(input).(string)
			if want := input[:maxInputChars]; got != want {
				t.Fatalf("rune ending on the limit was dropped: got %d bytes, want %d", len(got), len(want))
			}
		})
	}

	t.Run("short input untouched", func(t *testing.T) {
		const input = "Tiếng Việt 漢字 🔒"
		got, _ := sanitizeInput(input).(string)
		if got != input {
			t.Fatalf("sanitizeInput altered a short input: %q", got)
		}
	})

	t.Run("non-string input untouched", func(t *testing.T) {
		input := map[string]any{"k": "v"}
		got, ok := sanitizeInput(input).(map[string]any)
		if !ok || got["k"] != "v" {
			t.Fatalf("sanitizeInput altered a non-string input: %#v", sanitizeInput(input))
		}
	})
}

func TestSovereignWorkspaceNeverCallsExternalAPI(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cli := NewClient(Config{
		Enabled:       true,
		Endpoint:      srv.URL,
		APIKey:        "k",
		AllowLoopback: true,
	})
	_, err := cli.Evaluate(context.Background(), true, "hello", map[string]Question{"q": NewNoulQuestion("ok?")})
	if !errors.Is(err, ErrSovereignBlocked) {
		t.Fatalf("expected ErrSovereignBlocked, got %v", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("sovereign workspace must make zero outbound calls, got %d", hits.Load())
	}
}

func TestSSRFBlocksPrivateEndpointWithoutAllowLoopback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	cli := NewClient(Config{
		Enabled:       true,
		Endpoint:      srv.URL,
		APIKey:        "k",
		AllowLoopback: false,
	})
	_, err := cli.Evaluate(context.Background(), false, "x", map[string]Question{"q": NewNoulQuestion("ok?")})
	if err == nil {
		t.Fatal("expected SSRF block on loopback when AllowLoopback=false")
	}

	cliUserinfo := NewClient(Config{
		Enabled:  true,
		Endpoint: "https://user:pass@generativelanguage.googleapis.com/v1beta/decisions",
		APIKey:   "k",
	})
	_, err = cliUserinfo.Evaluate(context.Background(), false, "x", map[string]Question{"q": NewNoulQuestion("ok?")})
	if !errors.Is(err, redact.ErrSSRFBlocked) {
		t.Fatalf("expected ErrSSRFBlocked on userinfo URL, got %v", err)
	}
}

func TestTriageVerifyFailureStopsFlakyTestImmediately(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"failure_category": {Type: QuestionTypeChoice, Choice: string(VerifyCatFlakyUnrelated), Confidence: 0.94},
				"should_retry":     {Type: QuestionTypeNoul, Noul: 0.06, Confidence: 0.94},
			},
		})
	}))
	defer srv.Close()

	cli := NewClient(Config{Enabled: true, Endpoint: srv.URL, APIKey: "k", AllowLoopback: true})
	res := cli.TriageVerifyFailure(context.Background(), false, "4 Go files in internal/router", "FAIL FactoryDetail.test.tsx timed out in 5000ms", 0.85)
	if res.Category != VerifyCatFlakyUnrelated || res.ShouldRetry || !res.MeetsThreshold {
		t.Fatalf("expected flaky stop decision, got %+v", res)
	}

	// Low confidence must fail closed to ShouldRetry=true (no premature stop).
	resStrict := cli.TriageVerifyFailure(context.Background(), false, "diff", "tail", 0.99)
	if !resStrict.ShouldRetry || resStrict.MeetsThreshold {
		t.Fatalf("expected low-confidence fail-closed retry=true, got %+v", resStrict)
	}
}

func TestScorePRCardAndRiskAndFindingsBatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CreateDecisionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if _, isPR := req.Questions["pr_rubric"]; isPR {
			_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
				Answers: map[string]Answer{
					"pr_rubric":                    {Type: QuestionTypeScore, Score: 3.95, Confidence: 0.95},
					"semantic_risk":                {Type: QuestionTypeChoice, Choice: "low", Confidence: 0.96},
					"weakens_auth_or_tenant_guard": {Type: QuestionTypeNoul, Noul: 0.02, Confidence: 0.98},
					"weakens_or_deletes_tests":     {Type: QuestionTypeNoul, Noul: 0.01, Confidence: 0.99},
					"unrelated_scope_creep":        {Type: QuestionTypeNoul, Noul: 0.03, Confidence: 0.97},
					"proof_matches_bug":            {Type: QuestionTypeNoul, Noul: 0.96, Confidence: 0.96},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"tp_0":  {Type: QuestionTypeNoul, Noul: 0.93, Confidence: 0.93},
				"dup_0": {Type: QuestionTypeNoul, Noul: 0.05, Confidence: 0.95},
				"sev_0": {Type: QuestionTypeChoice, Choice: "high", Confidence: 0.91},
				"tp_1":  {Type: QuestionTypeNoul, Noul: 0.04, Confidence: 0.96},
				"dup_1": {Type: QuestionTypeNoul, Noul: 0.02, Confidence: 0.98},
				"sev_1": {Type: QuestionTypeChoice, Choice: "low", Confidence: 0.94},
			},
		})
	}))
	defer srv.Close()

	cli := NewClient(Config{Enabled: true, Endpoint: srv.URL, APIKey: "k", AllowLoopback: true})
	pr := cli.ScorePRCardAndRisk(context.Background(), false, "Fix typo in README", "+fixed", "passed=true", 0.92)
	if !pr.MeetsFastTrack || pr.RubricScore < 4.9 || pr.SemanticRisk != "low" {
		t.Fatalf("expected fast-track 5/5 low-risk PR, got %+v", pr)
	}

	triaged, ok := cli.TriageSecurityFindings(context.Background(), false, []FindingCandidate{
		{Title: "Auth bypass", Body: "nil lookup skips owner check", Files: []string{"internal/router/a.go"}},
		{Title: "False positive comment", Body: "comment mentions token", Files: []string{"internal/router/b.go"}},
	}, nil, 0.90)
	if !ok || len(triaged) != 2 {
		t.Fatalf("expected 2 triaged findings, got ok=%v len=%d", ok, len(triaged))
	}
	if triaged[0].DropAsFalsePos || triaged[0].Severity != "high" {
		t.Fatalf("expected finding 0 kept as high TP, got %+v", triaged[0])
	}
	if !triaged[1].DropAsFalsePos {
		t.Fatalf("expected finding 1 dropped as high-confidence FP, got %+v", triaged[1])
	}
}
