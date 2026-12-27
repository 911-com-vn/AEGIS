package eval

import "testing"

func TestEvaluateDeterministicDiffMaxAddedAndForbiddenPaths(t *testing.T) {
	maxLines := 100
	sc := &CompiledScorer{
		Slug:         "verify-gate",
		Evaluator:    "deterministic",
		PassingScore: 0.8,
		Labels: []Label{
			{Value: "pass", Score: 1.0},
			{Value: "fail", Score: 0.0},
		},
		LabelByValue: map[string]Label{
			"pass": {Value: "pass", Score: 1.0},
			"fail": {Value: "fail", Score: 0.0},
		},
		Rules: []DeterministicRule{
			{Type: "diff_max_added", MaxAddedLines: &maxLines},
			{Type: "forbidden_paths_clean"},
		},
	}

	// Pass: deleted 1000 lines, added 25 <= 100, forbidden clean.
	resPass, err := EvaluateDeterministic(sc, EvalEvidence{
		JSON: map[string]any{
			"_verify": map[string]any{
				"diff_added":        25,
				"diff_deleted":      1000,
				"forbidden_ok":      true,
				"forbidden_touched": []string{},
			},
		},
	})
	if err != nil || !resPass.Passed || resPass.Classification != "pass" {
		t.Fatalf("expected pass, got res=%+v err=%v", resPass, err)
	}

	// Fail: added 250 > 100 and touched forbidden migration.
	resFail, err := EvaluateDeterministic(sc, EvalEvidence{
		JSON: map[string]any{
			"_verify": map[string]any{
				"diff_added":        250,
				"forbidden_ok":      false,
				"forbidden_touched": []string{"db/migrations/0005_init.sql"},
			},
		},
	})
	if err != nil || resFail.Passed || resFail.Classification != "fail" {
		t.Fatalf("expected fail, got res=%+v err=%v", resFail, err)
	}
}
