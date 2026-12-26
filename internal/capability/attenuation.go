package capability

import (
	"errors"
	"fmt"
)

// Errors returned by Attenuate. Each is typed so the minting
// endpoint can map to 422 Unprocessable with a distinct audit reason.
var (
	ErrAttenuateDepth   = errors.New("attenuate: depth must be parent.Depth + 1")
	ErrAttenuateScope   = errors.New("attenuate: derived scope must be subset of parent")
	ErrAttenuateBudget  = errors.New("attenuate: derived budget_id must equal parent's")
	ErrAttenuateMaxDepth = errors.New("attenuate: derived max_depth cannot exceed parent's")
	ErrAttenuateWorkspace = errors.New("attenuate: derived workspace must equal parent's")
	ErrAttenuateRisk      = errors.New("attenuate: derived risk_class cannot exceed parent's")
	ErrAttenuateExpiry    = errors.New("attenuate: derived token cannot outlive parent")
	// F12 D3: derived roles/tags must be a subset of the parent's.
	ErrAttenuateRole = errors.New("attenuate: derived roles must be subset of parent")
	ErrAttenuateTag  = errors.New("attenuate: derived tags must be subset of parent")
)

// Attenuate returns the derived Claims with three F6 invariants:
//   D1: derived.Depth == parent.Depth + 1   (delegation steps down)
//       derived.MaxDepth <= parent.MaxDepth (the child is bounded)
//   D2: derived.Scope ⊆ parent.Scope        (scope shrinks; set compare)
//   D3: derived.BudgetID == parent.BudgetID (no new budgets for children)
//
// Returns ErrAttenuate* on violation. Callers should map to 422.
func Attenuate(parent, derived *Claims) error {
	if parent == nil || derived == nil {
		return errors.New("attenuate: nil claim")
	}
	if derived.Depth != parent.Depth+1 {
		return fmt.Errorf("%w: got %d want %d", ErrAttenuateDepth, derived.Depth, parent.Depth+1)
	}
	if derived.MaxDepth > parent.MaxDepth {
		return fmt.Errorf("%w: got %d parent %d", ErrAttenuateMaxDepth, derived.MaxDepth, parent.MaxDepth)
	}
	if !subsetScope(derived.Scope, parent.Scope) {
		return fmt.Errorf("%w: derived=%v parent=%v", ErrAttenuateScope, derived.Scope, parent.Scope)
	}
	if derived.Workspace != parent.Workspace {
		return fmt.Errorf("%w: derived=%q parent=%q", ErrAttenuateWorkspace, derived.Workspace, parent.Workspace)
	}
	if riskRank(derived.RiskClass) > riskRank(parent.RiskClass) {
		return fmt.Errorf("%w: derived=%q parent=%q", ErrAttenuateRisk, derived.RiskClass, parent.RiskClass)
	}
	if derived.ExpiresAt.After(parent.ExpiresAt) {
		return fmt.Errorf("%w: derived=%s parent=%s", ErrAttenuateExpiry, derived.ExpiresAt, parent.ExpiresAt)
	}
	if derived.BudgetID != parent.BudgetID {
		return fmt.Errorf("%w: derived=%q parent=%q", ErrAttenuateBudget, derived.BudgetID, parent.BudgetID)
	}
	// F12 D3: derived roles/tags must be a subset of the parent's. An
	// empty derived list inherits the parent's (AttenuateStrings).
	if _, err := AttenuateStrings(parent.Roles, derived.Roles); err != nil {
		return fmt.Errorf("%w: %v", ErrAttenuateRole, err)
	}
	if _, err := AttenuateStrings(parent.Tags, derived.Tags); err != nil {
		return fmt.Errorf("%w: %v", ErrAttenuateTag, err)
	}
	// F20-F5: a derived token cannot widen or change the artifact/run pin.
	if derived.FactoryID != parent.FactoryID || derived.WorkItemID != parent.WorkItemID ||
		derived.StageRunID != parent.StageRunID || derived.RunID != parent.RunID {
		return fmt.Errorf("%w: derived pin scope must equal parent", ErrAttenuateScope)
	}
	return nil
}

// riskRank orders risk classes; an unknown one ranks highest, so it is never
// accepted under a known parent.
func riskRank(r RiskClass) int {
	for i, c := range []RiskClass{RiskRead, RiskWriteLocal, RiskWriteShared, RiskEgress, RiskDestructive} {
		if r == c {
			return i
		}
	}
	return len("unknown")
}

// subsetScope returns true if a ⊆ b (every element of a is in b).
func subsetScope(a, b Scope) bool {
	if len(a) == 0 {
		return true
	}
	set := make(map[string]struct{}, len(b))
	for _, s := range b {
		set[s] = struct{}{}
	}
	for _, s := range a {
		if _, ok := set[s]; !ok {
			return false
		}
	}
	return true
}
