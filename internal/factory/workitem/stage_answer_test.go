package workitem

import (
	"reflect"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/definition"
)

func TestValidateStageAnswer(t *testing.T) {
	schema := StageOutputSchema{Fields: []definition.ContractField{
		{Name: "summary", Type: "string", Required: true}, {Name: "score", Type: "number", Required: true},
		{Name: "passed", Type: "boolean", Required: true}, {Name: "findings", Type: "array"},
		{Name: "meta", Type: "object"}, {Name: "note", Type: "any"},
	}}
	check := func(name string, s StageOutputSchema, want []string, payload map[string]any) {
		t.Run(name, func(t *testing.T) {
			got := ValidateStageAnswer(s, payload)
			var codes []string
			for _, e := range got.Errors {
				codes = append(codes, e.Code)
			}
			if got.OK != (len(want) == 0) || !reflect.DeepEqual(codes, want) {
				t.Fatalf("ok=%v codes=%v, want ok=%v codes=%v", got.OK, codes, len(want) == 0, want)
			}
		})
	}
	check("complete", schema, nil, map[string]any{"summary": "ok", "score": 1.5, "passed": true, "findings": []any{"a"}, "meta": map[string]any{"k": "v"}, "note": 1})
	check("optional omitted, integer is a number", schema, nil, map[string]any{"summary": "ok", "score": 3, "passed": false, "extra": "ignored"})
	check("missing required", schema, []string{"missing", "missing"}, map[string]any{"summary": "ok"})
	check("null is missing", schema, []string{"missing"}, map[string]any{"summary": nil, "score": 1, "passed": true})
	check("wrong types", schema, []string{"type_mismatch", "type_mismatch", "type_mismatch", "type_mismatch", "type_mismatch"},
		map[string]any{"summary": 1, "score": "high", "passed": "yes", "findings": map[string]any{}, "meta": []any{}})
	check("nil payload", schema, []string{"missing", "missing", "missing"}, nil)
	check("empty schema", StageOutputSchema{}, nil, map[string]any{"x": 1})
	got := ValidateStageAnswer(schema, map[string]any{"score": "high"})
	if len(got.Errors) != 3 || got.Errors[0].Message != `field "summary" is required` || got.Errors[1].Message != `field "score" must be number, got string` {
		t.Fatalf("messages do not guide correction: %+v", got.Errors)
	}
}

func TestStepOwesAnswer(t *testing.T) {
	cases := []struct {
		requires, submitted, want bool
		exit                      int
	}{{false, false, false, 0}, {true, false, true, 0}, {true, true, false, 0}, {true, false, false, 1}, {true, true, false, -1}, {false, true, false, 0}}
	for _, tc := range cases {
		owes, reason := StepOwesAnswer(tc.requires, tc.exit, tc.submitted)
		if owes != tc.want || (reason != "") != owes {
			t.Errorf("StepOwesAnswer(%v, %d, %v) = (%v, %q), want owes=%v", tc.requires, tc.exit, tc.submitted, owes, reason, tc.want)
		}
	}
}

func TestCheckMonotonicClockDrift(t *testing.T) {
	s := time.Second
	cases := []struct {
		wall, mono, maxSkew, skew time.Duration
		drift                     bool
	}{{10 * s, 10 * s, 2 * s, 0, false}, {12 * s, 10 * s, 2 * s, 2 * s, false}, {13 * s, 10 * s, 2 * s, 3 * s, true},
		{5 * s, 10 * s, 2 * s, -5 * s, true}, {10 * s, 10 * s, 0, 0, false}, {11 * s, 10 * s, 0, s, true}, {-3 * s, s, 2 * s, -4 * s, true}}
	for _, tc := range cases {
		drift, skew := CheckMonotonicClockDrift(tc.wall, tc.mono, tc.maxSkew)
		if drift != tc.drift || skew != tc.skew {
			t.Errorf("CheckMonotonicClockDrift(%v, %v, %v) = (%v, %v), want (%v, %v)", tc.wall, tc.mono, tc.maxSkew, drift, skew, tc.drift, tc.skew)
		}
	}
}
