package blueprint

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// Fence names of the F16 envelopes (design §5.3g, §5.5).
const (
	OutputBlockFence   = "aegis-output"
	DecisionBlockFence = "aegis-decision"
)

// Decision actions of the foreman decision envelope.
const (
	DecisionActionAdvance  = "advance"
	DecisionActionAskHuman = "ask_human"
)

// CodeForemanDecisionInvalid is the error code of design §11.
const CodeForemanDecisionInvalid = "foreman_decision_invalid"

// maxOutputSummaryBytes bounds the unstructured summary (design §5.3g).
const maxOutputSummaryBytes = 2 << 10

// OutputEnvelope is the parsed `aegis-output` block of a stage run.
type OutputEnvelope struct {
	Summary      string         `json:"summary"`
	Outputs      map[string]any `json:"outputs"`
	PRURL        string         `json:"pr_url,omitempty"`
	Branch       string         `json:"branch,omitempty"`
	Unstructured bool           `json:"unstructured,omitempty"`
	ParseError   string         `json:"parse_error,omitempty"`
}

// DecisionEnvelope is the parsed `aegis-decision` block of a foreman turn.
type DecisionEnvelope struct {
	Action     string   `json:"action"`
	To         string   `json:"to,omitempty"`
	RuleIndex  *int     `json:"rule_index,omitempty"`
	Why        string   `json:"why,omitempty"`
	Confidence *float64 `json:"confidence,omitempty"`
	Question   string   `json:"question,omitempty"`
}

// DecisionError marks a foreman decision that cannot be trusted.
type DecisionError struct {
	Code    string
	Message string
}

func (e *DecisionError) Error() string { return e.Code + ": " + e.Message }

// ParseOutput reads the last valid `aegis-output` block of a stage run.
// A missing or broken block is not fatal: the run continues with an
// unstructured summary (design §5.3g, §11).
func ParseOutput(text string) OutputEnvelope {
	blocks := fencedBlocks(text, OutputBlockFence)
	for i := len(blocks) - 1; i >= 0; i-- {
		var env OutputEnvelope
		if err := json.Unmarshal([]byte(blocks[i]), &env); err != nil {
			continue
		}
		if env.Outputs == nil {
			env.Outputs = map[string]any{}
		}
		return env
	}
	msg := "no " + OutputBlockFence + " block found"
	if len(blocks) > 0 {
		msg = OutputBlockFence + " block is not valid JSON"
	}
	return OutputEnvelope{
		Summary:      truncateText(text, maxOutputSummaryBytes),
		Outputs:      map[string]any{},
		Unstructured: true,
		ParseError:   msg,
	}
}

// ParseDecision reads the last valid `aegis-decision` block of a foreman turn.
// The second return value is false when no usable block exists.
func ParseDecision(text string) (DecisionEnvelope, bool) {
	blocks := fencedBlocks(text, DecisionBlockFence)
	for i := len(blocks) - 1; i >= 0; i-- {
		var env DecisionEnvelope
		if err := json.Unmarshal([]byte(blocks[i]), &env); err != nil {
			continue
		}
		if env.Action == "" {
			continue
		}
		return env, true
	}
	return DecisionEnvelope{}, false
}

// ParseAndValidateDecision parses the decision block and checks it against
// the ordered candidates of the current stage (design §5.5).
func ParseAndValidateDecision(text string, candidates []Edge) (DecisionEnvelope, error) {
	env, ok := ParseDecision(text)
	if !ok {
		return DecisionEnvelope{}, &DecisionError{
			Code:    CodeForemanDecisionInvalid,
			Message: "no valid " + DecisionBlockFence + " block in the foreman answer",
		}
	}
	if err := ValidateDecision(env, candidates); err != nil {
		return env, err
	}
	return env, nil
}

// ValidateDecision checks the decision against the ordered candidates: the
// rule_index must exist and the announced target must be the target of that
// candidate (design §5.5).
func ValidateDecision(env DecisionEnvelope, candidates []Edge) error {
	switch env.Action {
	case DecisionActionAskHuman:
		return nil
	case DecisionActionAdvance:
		if env.RuleIndex == nil {
			return &DecisionError{
				Code:    CodeForemanDecisionInvalid,
				Message: "decision has no rule_index",
			}
		}
		idx := *env.RuleIndex
		if idx < 0 || idx >= len(candidates) {
			return &DecisionError{
				Code:    CodeForemanDecisionInvalid,
				Message: fmt.Sprintf("rule_index %d is out of range (candidates: %d)", idx, len(candidates)),
			}
		}
		if env.To == "" {
			return &DecisionError{
				Code:    CodeForemanDecisionInvalid,
				Message: "decision announces no target",
			}
		}
		if env.To != candidates[idx].Target {
			return &DecisionError{
				Code:    CodeForemanDecisionInvalid,
				Message: fmt.Sprintf("decision target %q does not match candidate %d target %q", env.To, idx, candidates[idx].Target),
			}
		}
		return nil
	default:
		return &DecisionError{
			Code:    CodeForemanDecisionInvalid,
			Message: fmt.Sprintf("unknown decision action %q", env.Action),
		}
	}
}

// LastBlock returns the last fenced block of that name that holds a JSON object.
func LastBlock(text, fence string) (map[string]any, bool) {
	blocks := fencedBlocks(text, fence)
	for i := len(blocks) - 1; i >= 0; i-- {
		var m map[string]any
		if json.Unmarshal([]byte(blocks[i]), &m) == nil && m != nil {
			return m, true
		}
	}
	return nil, false
}

// fencedBlocks returns the bodies of every fenced block with the given fence
// name, in document order. Unterminated blocks are ignored.
func fencedBlocks(text, fence string) []string {
	var out []string
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		trimmed := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(trimmed, "```"+fence) {
			continue
		}
		rest := strings.TrimPrefix(trimmed, "```"+fence)
		if rest != "" && !strings.HasPrefix(rest, " ") {
			continue
		}
		var body []string
		closed := false
		for j := i + 1; j < len(lines); j++ {
			if strings.TrimSpace(lines[j]) == "```" {
				closed = true
				i = j
				break
			}
			body = append(body, lines[j])
		}
		if !closed {
			continue
		}
		out = append(out, strings.Join(body, "\n"))
	}
	return out
}

// truncateText cuts a text at a rune boundary.
func truncateText(s string, max int) string {
	if len(s) <= max {
		return s
	}
	cut := s[:max]
	for len(cut) > 0 && !utf8.ValidString(cut) {
		cut = cut[:len(cut)-1]
	}
	return cut
}
