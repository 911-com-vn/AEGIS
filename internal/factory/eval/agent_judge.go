package eval

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// DF-20: 4-rubric reference-free Agent LLM Judge inspired by Dify
// core/evaluation/agent/agent_judge_evaluator.py.
//
// Additive design: leaves ValidateJudgeOutput completely untouched (GitNexus
// CRITICAL blast radius protection across 20 processes).

const (
	RubricModeClassification = "classification"
	RubricModeAgent4Rubric   = "agent_4rubric"

	MaxAgentJudgeSteps        = 80
	MaxAgentJudgeStringChars  = 8000
	MaxAgentJudgePayloadBytes = 64 << 10
)

var (
	TaskCompletionWeights = map[string]float64{
		"goal_satisfaction":                    0.45,
		"correctness_and_evidence_consistency": 0.35,
		"completeness":                         0.20,
	}
	TrajectoryQualityWeights = map[string]float64{
		"progress_and_coherence": 0.30,
		"efficiency":             0.25,
		"observation_usage":      0.25,
		"error_recovery":         0.20,
	}
	ToolSelectionWeights = map[string]float64{
		"required_capability_coverage": 0.40,
		"selected_tool_fit":            0.40,
		"irrelevant_selection_avoidance": 0.20,
	}
	ToolArgumentWeights = map[string]float64{
		"schema_conformance":          0.20,
		"required_parameter_coverage": 0.20,
		"semantic_value_correctness":  0.45,
		"context_consistency":         0.15,
	}
)

type CriterionAssessment struct {
	Applicable      bool     `json:"applicable"`
	Score           *float64 `json:"score"`
	Reason          string   `json:"reason"`
	EvidenceStepIDs []string `json:"evidence_step_ids,omitempty"`
}

func (c CriterionAssessment) Validate(name string) error {
	if c.Applicable && c.Score == nil {
		return fmt.Errorf("criterion %q is applicable but missing score", name)
	}
	if !c.Applicable && c.Score != nil {
		return fmt.Errorf("criterion %q is inapplicable but has non-nil score", name)
	}
	if c.Score != nil && (*c.Score < 0 || *c.Score > 1) {
		return fmt.Errorf("criterion %q score %.3f out of [0,1]", name, *c.Score)
	}
	if strings.TrimSpace(c.Reason) == "" {
		return fmt.Errorf("criterion %q requires a non-empty reason", name)
	}
	return nil
}

// ComputeWeightedScore calculates the normalized score over applicable criteria
// only, preventing unfair zero penalties when a criterion does not apply.
func ComputeWeightedScore(criteria map[string]CriterionAssessment, weights map[string]float64) (*float64, error) {
	if len(criteria) == 0 {
		return nil, errors.New("no criteria provided")
	}
	sumW := 0.0
	sumScore := 0.0
	for name, w := range weights {
		c, ok := criteria[name]
		if !ok {
			continue
		}
		if err := c.Validate(name); err != nil {
			return nil, err
		}
		if !c.Applicable {
			continue
		}
		sumW += w
		sumScore += w * (*c.Score)
	}
	if sumW == 0 {
		return nil, nil
	}
	res := sumScore / sumW
	return &res, nil
}

type Agent4RubricOutput struct {
	TaskCompletion      map[string]CriterionAssessment `json:"task_completion"`
	TrajectoryQuality   map[string]CriterionAssessment `json:"trajectory_quality"`
	ToolSelection       map[string]CriterionAssessment `json:"tool_selection"`
	ToolArguments       map[string]CriterionAssessment `json:"tool_arguments"`
	FailedParameterPath []string                       `json:"failed_parameter_paths,omitempty"`
	EvidenceStepIDs     []string                       `json:"evidence_step_ids,omitempty"`
	Summary             string                         `json:"summary"`
}

type Agent4RubricScore struct {
	TaskCompletionScore    *float64            `json:"task_completion_score"`
	TrajectoryQualityScore *float64            `json:"trajectory_quality_score"`
	ToolSelectionScore     *float64            `json:"tool_selection_score"`
	ToolArgumentScore      *float64            `json:"tool_argument_score"`
	OverallScore           *float64            `json:"overall_score"`
	Raw                    Agent4RubricOutput  `json:"details"`
}

// ValidateAgent4RubricOutput validates JSON structure, applicability rules, and
// computes weighted rubric scores plus overall score.
func ValidateAgent4RubricOutput(raw string) (Agent4RubricScore, error) {
	raw = strings.TrimSpace(raw)
	if strings.HasPrefix(raw, "```") {
		if i := strings.Index(raw, "\n"); i >= 0 {
			raw = raw[i+1:]
		}
		raw = strings.TrimSuffix(strings.TrimSpace(raw), "```")
	}
	var out Agent4RubricOutput
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return Agent4RubricScore{}, fmt.Errorf("agent_4rubric invalid json: %w", err)
	}
	tc, err := ComputeWeightedScore(out.TaskCompletion, TaskCompletionWeights)
	if err != nil {
		return Agent4RubricScore{}, err
	}
	tq, err := ComputeWeightedScore(out.TrajectoryQuality, TrajectoryQualityWeights)
	if err != nil {
		return Agent4RubricScore{}, err
	}
	ts, err := ComputeWeightedScore(out.ToolSelection, ToolSelectionWeights)
	if err != nil {
		return Agent4RubricScore{}, err
	}
	ta, err := ComputeWeightedScore(out.ToolArguments, ToolArgumentWeights)
	if err != nil {
		return Agent4RubricScore{}, err
	}
	var vals []float64
	for _, p := range []*float64{tc, tq, ts, ta} {
		if p != nil {
			vals = append(vals, *p)
		}
	}
	var overall *float64
	if len(vals) > 0 {
		sum := 0.0
		for _, v := range vals {
			sum += v
		}
		avg := sum / float64(len(vals))
		overall = &avg
	}
	return Agent4RubricScore{
		TaskCompletionScore:    tc,
		TrajectoryQualityScore: tq,
		ToolSelectionScore:     ts,
		ToolArgumentScore:      ta,
		OverallScore:           overall,
		Raw:                    out,
	}, nil
}

// SanitizeTrajectorySteps scrubs secrets and bounds step count and payload size.
func SanitizeTrajectorySteps(steps []string) ([]string, bool) {
	truncated := false
	if len(steps) > MaxAgentJudgeSteps {
		steps = steps[len(steps)-MaxAgentJudgeSteps:]
		truncated = true
	}
	out := make([]string, 0, len(steps))
	total := 0
	for _, s := range steps {
		clean, _ := ScrubTranscript(s)
		if len(clean) > MaxAgentJudgeStringChars {
			clean = clean[:MaxAgentJudgeStringChars] + "… [truncated]"
			truncated = true
		}
		if total+len(clean) > MaxAgentJudgePayloadBytes {
			truncated = true
			break
		}
		total += len(clean)
		out = append(out, clean)
	}
	return out, truncated
}
