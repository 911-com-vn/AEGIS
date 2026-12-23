package automation

import "testing"

func TestEvaluateRoutineOutput(t *testing.T) {
	q := EvaluateRoutineOutput("routine_no_update", "side")
	if !q.Suppress || q.ThreadScope != ThreadScopeSide {
		t.Fatalf("expected suppressed side output, got %+v", q)
	}
	p := EvaluateRoutineOutput("2 PRs failed CI", "side")
	if p.Suppress || p.ThreadScope != ThreadScopeSide {
		t.Fatalf("expected published side output, got %+v", p)
	}
	d := EvaluateRoutineOutput("hello", "")
	if d.Suppress || d.ThreadScope != ThreadScopeMain {
		t.Fatalf("expected default main scope, got %+v", d)
	}
}
