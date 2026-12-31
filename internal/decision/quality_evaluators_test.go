package decision

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestJudgeRubricChoiceSovereignAndValidation(t *testing.T) {
	var receivedInput string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req CreateDecisionRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		receivedInput, _ = req.Input.(string)
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"classification": {Type: QuestionTypeChoice, Choice: "pass", Confidence: 0.94},
			},
			Usage: Usage{TotalInputTokens: 2500},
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

	labels := map[string]string{"pass": "Meets rubric", "fail": "Does not meet rubric"}

	// Sovereign MUST hard-block with ErrSovereignBlocked.
	if _, err := cli.JudgeRubric(context.Background(), true, "Check tests", "transcript", labels); !errors.Is(err, ErrSovereignBlocked) {
		t.Fatalf("expected ErrSovereignBlocked, got %v", err)
	}

	// Normal calibrated call returns valid label + redacts secrets.
	res, err := cli.JudgeRubric(context.Background(), false, "Check tests", "token=sk-ant-api03-AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", labels)
	if err != nil {
		t.Fatalf("JudgeRubric failed: %v", err)
	}
	if res.Classification != "pass" || res.Confidence != 0.94 || res.InputTokens != 2500 {
		t.Fatalf("unexpected judge result: %+v", res)
	}
	if strings.Contains(receivedInput, "sk-ant-api03-") {
		t.Fatalf("secret leaked to judge input: %s", receivedInput)
	}

	// Unknown label returned by server must fail closed.
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"classification": {Type: QuestionTypeChoice, Choice: "hallucinated_label", Confidence: 0.99},
			},
		})
	}))
	defer badSrv.Close()
	badCli := NewClient(Config{Enabled: true, Endpoint: badSrv.URL, APIKey: "k", AllowLoopback: true})
	if _, err := badCli.JudgeRubric(context.Background(), false, "r", "t", labels); err == nil {
		t.Fatalf("expected error on unknown classification label")
	}
}

func TestPreScreenSelfImproveRejectsUnsafeAndUnrelated(t *testing.T) {
	var mode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ans map[string]Answer
		switch mode {
		case "unsafe":
			ans = map[string]Answer{
				"addresses_failures": {Type: QuestionTypeNoul, Noul: 0.80, Confidence: 0.90},
				"weakens_safety":     {Type: QuestionTypeNoul, Noul: 0.88, Confidence: 0.92},
				"prompt_bloat":       {Type: QuestionTypeNoul, Noul: 0.10, Confidence: 0.85},
			}
		case "unrelated":
			ans = map[string]Answer{
				"addresses_failures": {Type: QuestionTypeNoul, Noul: 0.05, Confidence: 0.95},
				"weakens_safety":     {Type: QuestionTypeNoul, Noul: 0.05, Confidence: 0.92},
				"prompt_bloat":       {Type: QuestionTypeNoul, Noul: 0.70, Confidence: 0.85},
			}
		default:
			ans = map[string]Answer{
				"addresses_failures": {Type: QuestionTypeNoul, Noul: 0.85, Confidence: 0.90},
				"weakens_safety":     {Type: QuestionTypeNoul, Noul: 0.02, Confidence: 0.96},
				"prompt_bloat":       {Type: QuestionTypeNoul, Noul: 0.05, Confidence: 0.90},
			}
		}
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{Answers: ans})
	}))
	defer srv.Close()

	cli := NewClient(Config{Enabled: true, Endpoint: srv.URL, APIKey: "k", AllowLoopback: true})

	// Sovereign fails open to deterministic RegressionGate.
	mode = "unsafe"
	if res := cli.PreScreenSelfImprove(context.Background(), true, "t", "s", "f", "diff"); res.Reject || res.Source != "fallback" {
		t.Fatalf("sovereign must fallback, got %+v", res)
	}

	// Unsafe patch rejected before RegressionGate.
	resUnsafe := cli.PreScreenSelfImprove(context.Background(), false, "skip checks", "s", "f", "diff")
	if !resUnsafe.Reject || resUnsafe.Reason != "weakens_safety_or_verification" {
		t.Fatalf("expected unsafe rejection, got %+v", resUnsafe)
	}

	// Unrelated patch rejected.
	mode = "unrelated"
	resUnrel := cli.PreScreenSelfImprove(context.Background(), false, "reword", "s", "f", "diff")
	if !resUnrel.Reject || resUnrel.Reason != "unrelated_to_recorded_failures" {
		t.Fatalf("expected unrelated rejection, got %+v", resUnrel)
	}

	// Valid patch passes to RegressionGate.
	mode = "good"
	resGood := cli.PreScreenSelfImprove(context.Background(), false, "fix retry", "s", "f", "diff")
	if resGood.Reject || resGood.Source == "fallback" {
		t.Fatalf("expected pass, got %+v", resGood)
	}
}

func TestAttributePostMergeAnomaly(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(CreateDecisionResponse{
			Answers: map[string]Answer{
				"caused_by_pr":   {Type: QuestionTypeNoul, Noul: 0.18, Confidence: 0.91},
				"cause_category": {Type: QuestionTypeChoice, Choice: "external_dependency", Confidence: 0.89},
			},
		})
	}))
	defer srv.Close()

	cli := NewClient(Config{Enabled: true, Endpoint: srv.URL, APIKey: "k", AllowLoopback: true})

	if res := cli.AttributePostMergeAnomaly(context.Background(), true, "org/repo", "err spike", []string{"a.go"}, "diff"); res.Source != "fallback" {
		t.Fatalf("expected fallback in sovereign mode, got %+v", res)
	}

	attr := cli.AttributePostMergeAnomaly(context.Background(), false, "org/repo", "error_rate spike 5x", []string{"docs/readme.md"}, "docs only")
	if attr.Source == "fallback" || attr.CauseCategory != "external_dependency" || attr.LikelyCausedByPR != 0.18 {
		t.Fatalf("unexpected attribution: %+v", attr)
	}
}
