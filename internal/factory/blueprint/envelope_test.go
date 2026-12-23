// envelope_test.go — unit tests of the F16 output/decision envelopes and the
// decision evidence helpers (design §5.3g, §5.5).
package blueprint

import (
	"errors"
	"strings"
	"testing"
)

const fence = "```"

// TestParseOutputValid reads a well formed output block.
func TestParseOutputValid(t *testing.T) {
	text := "some prose\n" + fence + "aegis-output\n" +
		`{"summary":"done","outputs":{"files":2},"pr_url":"https://example.test/pr/1","branch":"feature/x"}` + "\n" +
		fence + "\n"

	env := ParseOutput(text)
	if env.Unstructured {
		t.Error("envelope is unstructured, want a parsed block")
	}
	if env.Summary != "done" {
		t.Errorf("summary = %q, want done", env.Summary)
	}
	if env.Outputs["files"] != float64(2) {
		t.Errorf("outputs = %v, want files=2", env.Outputs)
	}
	if env.PRURL != "https://example.test/pr/1" || env.Branch != "feature/x" {
		t.Errorf("pr_url/branch = %q/%q", env.PRURL, env.Branch)
	}
}

// TestParseOutputUsesLastValidBlock proves the last valid block wins and that a
// broken block falls back to the previous valid one.
func TestParseOutputUsesLastValidBlock(t *testing.T) {
	valid := fence + "aegis-output\n" + `{"summary":"first","outputs":{}}` + "\n" + fence + "\n"
	broken := fence + "aegis-output\n" + `{"summary":` + "\n" + fence + "\n"

	env := ParseOutput(valid + broken)
	if env.Summary != "first" {
		t.Errorf("summary = %q, want the last valid block (first)", env.Summary)
	}
	if env.Unstructured {
		t.Error("envelope is unstructured, want the previous valid block")
	}

	env = ParseOutput(broken)
	if !env.Unstructured {
		t.Error("envelope is structured, want the unstructured fallback")
	}
	if env.ParseError == "" {
		t.Error("parse error is empty, want a reason")
	}
	if len(env.Outputs) != 0 {
		t.Errorf("outputs = %v, want an empty map", env.Outputs)
	}
}

// TestParseOutputMissingBlock proves a run without an output block keeps going
// with the raw text as summary.
func TestParseOutputMissingBlock(t *testing.T) {
	text := strings.Repeat("plain output line\n", 400)
	env := ParseOutput(text)
	if !env.Unstructured {
		t.Error("envelope is structured, want the unstructured fallback")
	}
	if len(env.Summary) > maxOutputSummaryBytes {
		t.Errorf("summary is %d bytes, want at most %d", len(env.Summary), maxOutputSummaryBytes)
	}
}

// TestParseDecision reads a foreman decision block.
func TestParseDecision(t *testing.T) {
	text := "reasoning\n" + fence + "aegis-decision\n" +
		`{"action":"advance","to":"implement","rule_index":0,"why":"gate approved","confidence":0.86}` + "\n" +
		fence + "\n"

	env, ok := ParseDecision(text)
	if !ok {
		t.Fatal("no decision parsed")
	}
	if env.Action != DecisionActionAdvance {
		t.Errorf("action = %q, want advance", env.Action)
	}
	if env.To != "implement" {
		t.Errorf("to = %q, want implement", env.To)
	}
	if env.RuleIndex == nil || *env.RuleIndex != 0 {
		t.Errorf("rule_index = %v, want 0", env.RuleIndex)
	}
	if env.Why != "gate approved" {
		t.Errorf("why = %q", env.Why)
	}
	if env.Confidence == nil || *env.Confidence != 0.86 {
		t.Errorf("confidence = %v, want 0.86", env.Confidence)
	}

	if _, ok := ParseDecision("no block here"); ok {
		t.Error("parsed a decision out of text without a block")
	}
}

// TestValidateDecision checks the rule_index and the announced target.
func TestValidateDecision(t *testing.T) {
	candidates := []Edge{
		{Target: "implement", When: "needs work", Index: 0},
		{Target: "review", When: "looks good", Index: 1},
	}

	idx := 1
	good := DecisionEnvelope{Action: DecisionActionAdvance, To: "review", RuleIndex: &idx}
	if err := ValidateDecision(good, candidates); err != nil {
		t.Errorf("valid decision rejected: %v", err)
	}

	wrongIndex := 5
	outOfRange := DecisionEnvelope{Action: DecisionActionAdvance, To: "review", RuleIndex: &wrongIndex}
	err := ValidateDecision(outOfRange, candidates)
	if err == nil {
		t.Error("out of range rule_index accepted")
	} else {
		var de *DecisionError
		if !errors.As(err, &de) {
			t.Fatalf("error = %T, want *DecisionError", err)
		}
		if de.Code != CodeForemanDecisionInvalid {
			t.Errorf("code = %q, want %q", de.Code, CodeForemanDecisionInvalid)
		}
	}

	zero := 0
	wrongTarget := DecisionEnvelope{Action: DecisionActionAdvance, To: "review", RuleIndex: &zero}
	if err := ValidateDecision(wrongTarget, candidates); err == nil {
		t.Error("decision whose target does not match the candidate was accepted")
	}

	noIndex := DecisionEnvelope{Action: DecisionActionAdvance, To: "review"}
	if err := ValidateDecision(noIndex, candidates); err == nil {
		t.Error("decision without rule_index was accepted")
	}

	unknown := DecisionEnvelope{Action: "teleport", To: "review"}
	if err := ValidateDecision(unknown, candidates); err == nil {
		t.Error("unknown action was accepted")
	}

	askHuman := DecisionEnvelope{Action: DecisionActionAskHuman, Question: "which branch?"}
	if err := ValidateDecision(askHuman, candidates); err != nil {
		t.Errorf("ask_human decision rejected: %v", err)
	}
}

// TestParseAndValidateDecision parses and checks in one step.
func TestParseAndValidateDecision(t *testing.T) {
	candidates := []Edge{{Target: "implement", Index: 0}, {Target: "review", Index: 1}}

	good := fence + "aegis-decision\n" + `{"action":"advance","to":"implement","rule_index":0}` + "\n" + fence + "\n"
	env, err := ParseAndValidateDecision(good, candidates)
	if err != nil {
		t.Fatalf("valid decision rejected: %v", err)
	}
	if env.To != "implement" {
		t.Errorf("to = %q, want implement", env.To)
	}

	bad := fence + "aegis-decision\n" + `{"action":"advance","to":"review","rule_index":0}` + "\n" + fence + "\n"
	if _, err := ParseAndValidateDecision(bad, candidates); err == nil {
		t.Error("decision with a mismatching target was accepted")
	}

	if _, err := ParseAndValidateDecision("no block", candidates); err == nil {
		t.Error("missing decision block was accepted")
	}
}

// TestEvidenceHelpers covers the deterministic inputs hash and the builder.
func TestEvidenceHelpers(t *testing.T) {
	a := InputsSHA256("stage:spec", "candidates:implement|review")
	b := InputsSHA256("stage:spec", "candidates:implement|review")
	if a != b {
		t.Errorf("inputs hash is not deterministic: %q vs %q", a, b)
	}
	if len(a) != 64 {
		t.Errorf("inputs hash is %d chars, want 64", len(a))
	}
	c := InputsSHA256("stage:spec", "candidates:review|implement")
	if a == c {
		t.Error("different inputs hash to the same value")
	}

	edges := []Edge{
		{Target: "implement", When: "needs work", Index: 0},
		{Target: "review", When: "looks good", Index: 1},
	}
	ev := EvidenceWith(Evidence{},
		WithKind(EvidenceKindTransition),
		WithMethod(EvidenceMethodForeman),
		WithStage("spec"),
		WithRationale("gate approved"),
		WithConfidence(0.86),
		WithCandidates(CandidatesFromEdges(edges, 1)),
		WithChosen(map[string]any{"to": "review"}),
		WithJudgeRun("run_123"),
		WithWorker("foreman"),
		WithModel("claude:demo"),
		WithInputs("stage:spec", "candidates:implement|review"))

	if ev.Kind != EvidenceKindTransition || ev.Method != EvidenceMethodForeman {
		t.Errorf("kind/method = %q/%q", ev.Kind, ev.Method)
	}
	if ev.Confidence == nil || *ev.Confidence != 0.86 {
		t.Errorf("confidence = %v, want 0.86", ev.Confidence)
	}
	if len(ev.Candidates) != 2 {
		t.Fatalf("candidates = %v, want 2 rows", ev.Candidates)
	}
	if ev.Candidates[0]["verdict"] != VerdictNotSelected {
		t.Errorf("candidate 0 verdict = %v, want %s", ev.Candidates[0]["verdict"], VerdictNotSelected)
	}
	if ev.Candidates[1]["verdict"] != VerdictSelected {
		t.Errorf("candidate 1 verdict = %v, want %s", ev.Candidates[1]["verdict"], VerdictSelected)
	}
	if ev.Candidates[1]["to"] != "review" {
		t.Errorf("candidate 1 target = %v, want review", ev.Candidates[1]["to"])
	}
	if ev.InputsSHA256 != InputsSHA256("stage:spec", "candidates:implement|review") {
		t.Errorf("inputs hash = %q", ev.InputsSHA256)
	}

	empty := EvidenceWith(Evidence{})
	if empty.Candidates == nil || empty.Chosen == nil {
		t.Error("builder left nil candidates or chosen")
	}
	if empty.InputsSHA256 == "" {
		t.Error("builder left an empty inputs hash")
	}
}
