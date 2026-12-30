package workitem

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/decision"
)

func TestCombineRiskLevelsNeverDowngradesHigh(t *testing.T) {
	if got := combineRiskLevels("high", "low"); got != "high" {
		t.Fatalf("high must never downgrade to low, got %q", got)
	}
	if got := combineRiskLevels("low", "high"); got != "high" {
		t.Fatalf("low should escalate to high, got %q", got)
	}
	if got := combineRiskLevels("medium", "low"); got != "medium" {
		t.Fatalf("medium must never downgrade to low, got %q", got)
	}
	if got := combineRiskLevels("", "low"); got != "high" {
		t.Fatalf("empty deterministic risk must fail-closed to high, got %q", got)
	}
}

func TestVerifyRefusalBrakeSameFailureTwiceStopsRework(t *testing.T) {
	h, ctx := resilienceStart(t)
	wi, err := h.store.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Earlier completed stage run refused by verify with identical tail & tree_sha.
	sr1 := StageRun{
		ID: "sr_1", WorkItemID: wi.ID, Stage: "fix", Kind: KindStage, State: "completed", Attempt: 1,
		OutputJSON: map[string]any{
			"_verify": map[string]any{
				"passed":      false,
				"tree_sha":    "278122613dd3f9f3c5cc002e7c8e8e3ba2c78668",
				"output_tail": "FAIL tests/unit/FactoryDetail.test.tsx > Error: Test timed out in 5000ms.",
			},
		},
	}
	sr2 := StageRun{
		ID: "sr_2", WorkItemID: wi.ID, Stage: "fix", Kind: KindStage, State: "completed", Attempt: 1,
		OutputJSON: map[string]any{
			"_verify": map[string]any{
				"passed":      false,
				"tree_sha":    "278122613dd3f9f3c5cc002e7c8e8e3ba2c78668",
				"output_tail": "FAIL tests/unit/FactoryDetail.test.tsx > Error: Test timed out in 5000ms.",
			},
		},
	}
	_ = h.store.CreateStageRun(ctx, sr1)
	_ = h.store.CreateStageRun(ctx, sr2)

	dec, err := h.svc.svcEvaluateVerifyRefusalBrake(ctx, wi, sr2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dec.AllowRetry || dec.BrakeReason != BrakeReasonSameFailureTwice {
		t.Fatalf("expected same_failure_twice stop on attempt 2, got %+v", dec)
	}
}

func TestVerifyRefusalBrakeDecision2StopsFlakyTestOnAttempt1(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"failure_category": {Type: decision.QuestionTypeChoice, Choice: string(decision.VerifyCatFlakyUnrelated), Confidence: 0.93},
				"should_retry":     {Type: decision.QuestionTypeNoul, Noul: 0.05, Confidence: 0.95},
			},
		})
	}))
	defer srv.Close()

	h, ctx := resilienceStart(t)
	h.svc.cfg.DecisionClient = decision.NewClient(decision.Config{
		Enabled:       true,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		AllowLoopback: true,
	})
	wi, err := h.store.Get(ctx, h.wi.ID)
	if err != nil {
		t.Fatal(err)
	}

	sr1 := StageRun{
		ID: "sr_only_1", WorkItemID: wi.ID, Stage: "fix", Kind: KindStage, State: "completed", Attempt: 1,
		OutputJSON: map[string]any{
			"_verify": map[string]any{
				"passed":        false,
				"files_changed": 4,
				"tree_sha":      "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
				"output_tail":   "FAIL tests/unit/FactoryDetail.test.tsx > Error: Test timed out in 5000ms.",
			},
		},
	}
	_ = h.store.CreateStageRun(ctx, sr1)

	dec, err := h.svc.svcEvaluateVerifyRefusalBrake(ctx, wi, sr1)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if dec.AllowRetry || dec.BrakeReason != BrakeReasonVerifyInfraOrFlake {
		t.Fatalf("expected immediate verify_infra_or_flake brake on attempt 1, got %+v", dec)
	}
}
