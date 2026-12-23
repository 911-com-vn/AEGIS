package blueprint

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
)

// Evidence kinds and methods (design §5.5). They mirror the workitem
// constants; the blueprint package stays independent of the workitem
// package, which imports the compiler.
const (
	EvidenceKindEntry      = "entry"
	EvidenceKindGateWhen   = "gate_when"
	EvidenceKindTransition = "transition"

	EvidenceMethodDeterministic = "deterministic"
	EvidenceMethodForeman       = "foreman"

	VerdictSelected    = "selected"
	VerdictNotSelected = "not_selected"
)

// Evidence is one decision record. The shape matches the decision_evidence
// row of design §5.5 so the workitem store can persist it as is.
type Evidence struct {
	ID           string           `json:"id"`
	WorkItemID   string           `json:"work_item_id,omitempty"`
	EventID      int64            `json:"event_id,omitempty"`
	Kind         string           `json:"kind"`
	Method       string           `json:"method"`
	Stage        string           `json:"stage,omitempty"`
	Candidates   []map[string]any `json:"candidates"`
	Chosen       map[string]any   `json:"chosen,omitempty"`
	Rationale    string           `json:"rationale,omitempty"`
	Confidence   *float64         `json:"confidence,omitempty"`
	InputsSHA256 string           `json:"inputs_sha256"`
	JudgeRunID   string           `json:"judge_run_id,omitempty"`
	Worker       string           `json:"worker,omitempty"`
	Model        string           `json:"model,omitempty"`
}

// InputsSHA256 computes the deterministic sha256 of the decision inputs.
// Every part is length-prefixed so that two different part lists can never
// hash to the same value.
func InputsSHA256(parts ...string) string {
	h := sha256.New()
	for _, part := range parts {
		h.Write([]byte(strconv.Itoa(len(part))))
		h.Write([]byte{0x3a})
		h.Write([]byte(part))
		h.Write([]byte{0x0a})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// EvidenceOption customises one evidence record.
type EvidenceOption func(*Evidence)

// WithKind sets the evidence kind (entry, gate_when, transition).
func WithKind(kind string) EvidenceOption {
	return func(e *Evidence) { e.Kind = kind }
}

// WithMethod sets the decision method (deterministic, foreman).
func WithMethod(method string) EvidenceOption {
	return func(e *Evidence) { e.Method = method }
}

// WithStage sets the stage the decision was taken for.
func WithStage(stage string) EvidenceOption {
	return func(e *Evidence) { e.Stage = stage }
}

// WithWorkItemID binds the evidence to one work item.
func WithWorkItemID(id string) EvidenceOption {
	return func(e *Evidence) { e.WorkItemID = id }
}

// WithEventID binds the evidence to one timeline event.
func WithEventID(seq int64) EvidenceOption {
	return func(e *Evidence) { e.EventID = seq }
}

// WithRationale sets the human readable rationale of the decision.
func WithRationale(rationale string) EvidenceOption {
	return func(e *Evidence) { e.Rationale = rationale }
}

// WithConfidence sets the confidence of the decision.
func WithConfidence(confidence float64) EvidenceOption {
	return func(e *Evidence) { e.Confidence = &confidence }
}

// WithCandidates sets the ordered candidate list of the decision.
func WithCandidates(candidates []map[string]any) EvidenceOption {
	return func(e *Evidence) { e.Candidates = candidates }
}

// WithChosen sets the chosen target of the decision.
func WithChosen(chosen map[string]any) EvidenceOption {
	return func(e *Evidence) { e.Chosen = chosen }
}

// WithJudgeRun sets the run id of the foreman turn that decided.
func WithJudgeRun(runID string) EvidenceOption {
	return func(e *Evidence) { e.JudgeRunID = runID }
}

// WithWorker sets the worker that decided.
func WithWorker(worker string) EvidenceOption {
	return func(e *Evidence) { e.Worker = worker }
}

// WithModel sets the model that decided.
func WithModel(model string) EvidenceOption {
	return func(e *Evidence) { e.Model = model }
}

// WithInputs sets the deterministic inputs hash of the decision.
func WithInputs(parts ...string) EvidenceOption {
	return func(e *Evidence) { e.InputsSHA256 = InputsSHA256(parts...) }
}

// WithID sets the evidence id (dev_<ulid>).
func WithID(id string) EvidenceOption {
	return func(e *Evidence) { e.ID = id }
}

// EvidenceWith builds the decision evidence record of design §5.5.
func EvidenceWith(base Evidence, opts ...EvidenceOption) Evidence {
	ev := base
	for _, opt := range opts {
		if opt != nil {
			opt(&ev)
		}
	}
	if ev.Candidates == nil {
		ev.Candidates = []map[string]any{}
	}
	if ev.Chosen == nil {
		ev.Chosen = map[string]any{}
	}
	if ev.InputsSHA256 == "" {
		ev.InputsSHA256 = InputsSHA256(ev.Kind, ev.Method, ev.Stage, ev.Rationale)
	}
	return ev
}

// CandidateEntry renders one candidate row of the evidence.
func CandidateEntry(index int, target, when, verdict string) map[string]any {
	row := map[string]any{
		"index": index,
		"to":    target,
	}
	if when != "" {
		row["when"] = when
	}
	if verdict != "" {
		row["verdict"] = verdict
	}
	return row
}

// CandidatesFromEdges renders the ordered candidates of one stage and marks
// the chosen one. A chosenIndex below zero marks every candidate as not
// selected (the foreman asked a human).
func CandidatesFromEdges(edges []Edge, chosenIndex int) []map[string]any {
	out := make([]map[string]any, 0, len(edges))
	for _, e := range edges {
		verdict := VerdictNotSelected
		if chosenIndex >= 0 && e.Index == chosenIndex {
			verdict = VerdictSelected
		}
		out = append(out, CandidateEntry(e.Index, e.Target, e.When, verdict))
	}
	return out
}
