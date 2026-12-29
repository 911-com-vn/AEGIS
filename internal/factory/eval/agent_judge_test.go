package eval

import (
	"math"
	"strings"
	"testing"
)

func f64(v float64) *float64 { return &v }

func TestAgent4RubricJudgeApplicableAndWeights(t *testing.T) {
	raw := `{
		"task_completion": {
			"goal_satisfaction": {"applicable": true, "score": 1.0, "reason": "met", "evidence_step_ids": ["s1"]},
			"correctness_and_evidence_consistency": {"applicable": true, "score": 0.8, "reason": "consistent"},
			"completeness": {"applicable": false, "score": null, "reason": "not applicable"}
		},
		"trajectory_quality": {
			"progress_and_coherence": {"applicable": true, "score": 0.9, "reason": "smooth"},
			"efficiency": {"applicable": true, "score": 0.7, "reason": "ok"},
			"observation_usage": {"applicable": false, "score": null, "reason": "n/a"},
			"error_recovery": {"applicable": false, "score": null, "reason": "no errors"}
		},
		"tool_selection": {
			"required_capability_coverage": {"applicable": true, "score": 1.0, "reason": "good"}
		},
		"tool_arguments": {
			"schema_conformance": {"applicable": true, "score": 0.5, "reason": "minor mismatch"}
		},
		"failed_parameter_paths": ["args.timeout"],
		"summary": "solid run"
	}`
	score, err := ValidateAgent4RubricOutput(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	wantTC := (0.45*1.0 + 0.35*0.8) / (0.45 + 0.35)
	if score.TaskCompletionScore == nil || math.Abs(*score.TaskCompletionScore-wantTC) > 1e-6 {
		t.Fatalf("expected task_completion=%.4f, got %v", wantTC, score.TaskCompletionScore)
	}
	if score.OverallScore == nil {
		t.Fatal("expected overall score")
	}

	// Inapplicable criterion with non-nil score must fail closed.
	bad := strings.Replace(raw, `"applicable": false, "score": null`, `"applicable": false, "score": 0.5`, 1)
	if _, err := ValidateAgent4RubricOutput(bad); err == nil {
		t.Fatal("expected validation failure for inapplicable criterion with score")
	}
}

func TestSanitizeTrajectoryStepsBoundsAndRedacts(t *testing.T) {
	steps := []string{"Authorization: Bearer abcdefghijklmnopqrstuvwxyz123456"}
	clean, _ := SanitizeTrajectorySteps(steps)
	if strings.Contains(clean[0], "abcdefghijklmnopqrstuvwxyz") {
		t.Fatalf("expected secret scrubbed, got %q", clean[0])
	}
	many := make([]string, MaxAgentJudgeSteps+10)
	for i := range many {
		many[i] = "step"
	}
	out, trunc := SanitizeTrajectorySteps(many)
	if !trunc || len(out) != MaxAgentJudgeSteps {
		t.Fatalf("expected truncated to %d steps, got len=%d trunc=%v", MaxAgentJudgeSteps, len(out), trunc)
	}
}
