package watcher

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

func TestEvaluateSampleWithAttributionGuardsFalsePositiveAutoUndo(t *testing.T) {
	var prob float64
	var category string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"caused_by_pr":   {Type: decision.QuestionTypeNoul, Noul: prob, Confidence: 0.91},
				"cause_category": {Type: decision.QuestionTypeChoice, Choice: category, Confidence: 0.88},
			},
		})
	}))
	defer srv.Close()

	cli := decision.NewClient(decision.Config{
		Enabled:       true,
		Provider:      "gemini",
		Model:         decision.DefaultModel,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		Timeout:       2 * time.Second,
		AllowLoopback: true,
	})

	base := MetricSnapshot{ErrorRate: 0.002, LatencyP95MS: 100, ThroughputRPM: 100}
	spike := MetricSnapshot{ErrorRate: 0.040, LatencyP95MS: 300, ThroughputRPM: 40}
	lowRiskWatch := Watch{
		ID:              "w_docs",
		Repo:            "911-com-vn/AEGIS",
		RiskLevel:       "low",
		TouchedPaths:    []string{"docs/guide.md"},
		BaselineMetrics: base,
	}

	// Unrelated external outage (prob=0.15 < 0.70) downgrades auto-undo to undo_suggested.
	prob = 0.15
	category = "external_dependency"
	rExt := EvaluateSampleWithAttribution(context.Background(), cli, false, Policy{AutonomyLevel: LevelAct}, lowRiskWatch, spike, "docs typo fix")
	if rExt.ShouldAutoUndo || rExt.NextStatus != "undo_suggested" || rExt.Attribution == nil {
		t.Fatalf("expected downgrade on unrelated outage, got %+v", rExt)
	}
	if !strings.Contains(rExt.BlockReason, "external_dependency") {
		t.Fatalf("expected block reason to mention cause, got %q", rExt.BlockReason)
	}

	// High-probability PR regression (prob=0.92 >= 0.70) permits low-risk LevelAct auto-undo.
	prob = 0.92
	category = "code_regression"
	rReg := EvaluateSampleWithAttribution(context.Background(), cli, false, Policy{AutonomyLevel: LevelAct}, lowRiskWatch, spike, "broken handler")
	if !rReg.ShouldAutoUndo || rReg.NextStatus != "undo_executed" || rReg.Attribution == nil {
		t.Fatalf("expected auto-undo on high-prob regression, got %+v", rReg)
	}

	// Hard safety lock (money/auth path) MUST remain blocked even when Decision 2 says prob=0.99.
	moneyWatch := Watch{
		ID:              "w_pay",
		Repo:            "911-com-vn/AEGIS",
		RiskLevel:       "low",
		TouchedPaths:    []string{"internal/billing/charge.go"},
		BaselineMetrics: base,
	}
	prob = 0.99
	category = "code_regression"
	rMoney := EvaluateSampleWithAttribution(context.Background(), cli, false, Policy{AutonomyLevel: LevelAct}, moneyWatch, spike, "billing change")
	if rMoney.ShouldAutoUndo || rMoney.NextStatus != "undo_suggested" {
		t.Fatalf("money path MUST NEVER auto-undo even with high attribution, got %+v", rMoney)
	}

	// Sovereign mode MUST skip Decision 2 completely (Attribution == nil).
	rSov := EvaluateSampleWithAttribution(context.Background(), cli, true, Policy{AutonomyLevel: LevelAct}, lowRiskWatch, spike, "docs")
	if rSov.Attribution != nil {
		t.Fatalf("sovereign mode must not call Decision 2, got attribution=%+v", rSov.Attribution)
	}
}
