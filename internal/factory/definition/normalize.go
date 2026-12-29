package definition

import (
	"fmt"
	"strconv"
	"strings"
)

// DF-24: Pure, deterministic normalizer for LLM-generated blueprint conditions
// (inspired by Dify services/workflow_generation/graph_normalizers.py).
//
// Repairs unambiguous LLM mistakes while loudly rejecting ambiguous equality
// spellings (==, !=, <>) so callers never silently change workflow semantics.

var listOperators = map[string]bool{
	"in":     true,
	"not in": true,
	"all of": true,
}

var unambiguousASCIIOps = map[string]string{
	">=": "≥",
	"<=": "≤",
}

var ambiguousEqualityOps = map[string]bool{
	"==": true,
	"!=": true,
	"<>": true,
}

type NormalizationChange struct {
	Field string
	From  any
	To    any
}

// NormalizeCondition canonicalizes operator and value for one blueprint condition.
// IMPORTANT: bool is checked BEFORE int/float because numeric coercion can misread booleans.
func NormalizeCondition(operator string, value any) (canonOp string, canonVal any, changes []NormalizationChange, err error) {
	op := strings.TrimSpace(operator)
	if ambiguousEqualityOps[op] {
		return "", nil, nil, fmt.Errorf("ambiguous comparison operator %q: use 'is'/'is not' for strings or '='/'≠' for numbers", op)
	}
	canonOp = op
	if mapped, ok := unambiguousASCIIOps[op]; ok {
		canonOp = mapped
		changes = append(changes, NormalizationChange{Field: "operator", From: op, To: mapped})
	}
	canonVal = normalizeConditionValue(value, canonOp)
	if fmt.Sprintf("%T:%v", canonVal, canonVal) != fmt.Sprintf("%T:%v", value, value) {
		changes = append(changes, NormalizationChange{Field: "value", From: value, To: canonVal})
	}
	return canonOp, canonVal, changes, nil
}

func normalizeConditionValue(value any, operator string) any {
	switch v := value.(type) {
	case bool, nil:
		return v
	case int:
		s := strconv.Itoa(v)
		if listOperators[operator] {
			return []string{s}
		}
		return s
	case int64:
		s := strconv.FormatInt(v, 10)
		if listOperators[operator] {
			return []string{s}
		}
		return s
	case float64:
		var s string
		if v == float64(int64(v)) {
			s = strconv.FormatInt(int64(v), 10)
		} else {
			s = strconv.FormatFloat(v, 'f', -1, 64)
		}
		if listOperators[operator] {
			return []string{s}
		}
		return s
	case string:
		if listOperators[operator] {
			return []string{v}
		}
		return v
	case []any:
		out := make([]string, len(v))
		for i, item := range v {
			switch it := item.(type) {
			case string:
				out[i] = it
			case float64:
				if it == float64(int64(it)) {
					out[i] = strconv.FormatInt(int64(it), 10)
				} else {
					out[i] = strconv.FormatFloat(it, 'f', -1, 64)
				}
			default:
				out[i] = fmt.Sprint(it)
			}
		}
		return out
	default:
		return value
	}
}
