package workitem

import "github.com/aegis/aegis/internal/factory/blueprint"

// svcScope returns the blueprint scope the work item is currently inside. Every
// stage lookup goes through it: names in a nested group are not visible at the
// root.
func svcScope(root *blueprint.Compiled, wi WorkItem) *blueprint.Compiled {
	c := root
	for _, f := range wi.CurrentScope {
		st, ok := c.Stages[f.Group]
		if !ok || st.Scope == nil {
			return c
		}
		c = st.Scope
	}
	return c
}

// svcResumeEdges lists where a follow-up or hand-back may go: run the current
// stage again, or move on along its edges.
func svcResumeEdges(sc *blueprint.Compiled, stage string) []blueprint.Edge {
	st, ok := sc.Stages[stage]
	if !ok {
		return sc.Start
	}
	out := []blueprint.Edge{{Target: stage, When: "the current stage must be done again"}}
	out = append(out, st.To...)
	for i := range out {
		out[i].Index = i
	}
	return out
}
