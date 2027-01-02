package workitem

import (
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
)

// StageOutputSchema is the output contract of one stage; an empty field type accepts any value.
type StageOutputSchema struct {
	Fields []definition.ContractField `json:"fields"`
}

// StageFieldError is one problem with one field of a submitted answer.
type StageFieldError struct {
	Field   string `json:"field"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// StageAnswerValidationResult is the verdict on a submitted stage answer.
type StageAnswerValidationResult struct {
	OK     bool              `json:"ok"`
	Errors []StageFieldError `json:"errors"`
}

// ValidateStageAnswer checks an agent-submitted stage answer against the stage's output contract.
// It reports every problem per field, in schema order, so the agent can correct its answer and
// resubmit in the same turn. A field that is absent or null is missing; other keys are left alone.
func ValidateStageAnswer(schema StageOutputSchema, payload map[string]any) StageAnswerValidationResult {
	res := StageAnswerValidationResult{OK: true}
	for _, f := range schema.Fields {
		v, present := payload[f.Name]
		if !present || v == nil {
			if f.Required {
				res.Errors = append(res.Errors, StageFieldError{f.Name, "missing", fmt.Sprintf("field %q is required", f.Name)})
			}
			continue
		}
		want := definition.NormalizeContractType(f.Type)
		if got := stageAnswerValueType(v); want != "" && want != "any" && want != got {
			res.Errors = append(res.Errors, StageFieldError{f.Name, "type_mismatch", fmt.Sprintf("field %q must be %s, got %T", f.Name, want, v)})
		}
	}
	res.OK = len(res.Errors) == 0
	return res
}

// stageAnswerValueType names the contract type of a decoded answer value.
func stageAnswerValueType(v any) string {
	switch v.(type) {
	case string:
		return "string"
	case bool:
		return "boolean"
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64, float32, float64:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	}
	return ""
}

// StepOwesAnswer reports a step that finished cleanly without handing in the stage output its
// stage requires: a silent exit-0 completion. A step that exited non-zero already failed visibly.
func StepOwesAnswer(requiresOutput bool, exitCode int, submittedAnswer bool) (owes bool, reason string) {
	if !requiresOutput || submittedAnswer || exitCode != 0 {
		return false, ""
	}
	return true, "step exited 0 without submitting the stage answer this stage requires"
}

// CheckMonotonicClockDrift compares how far the wall clock moved with how far the monotonic clock
// moved over the same interval. skew is wallDelta minus monoDelta (positive when the wall clock
// ran ahead); drifted is true when its magnitude exceeds maxSkew.
func CheckMonotonicClockDrift(wallDelta, monoDelta, maxSkew time.Duration) (drifted bool, skew time.Duration) {
	skew = wallDelta - monoDelta
	return skew > maxSkew || -skew > maxSkew, skew
}
