package automation

import "testing"

func TestEvaluateRoutineOutputHardened(t *testing.T) {
	// Standalone & fused model markers suppress.
	if q := EvaluateRoutineOutput("routine_no_update", "side"); !q.Suppress || q.ThreadScope != ThreadScopeSide {
		t.Fatalf("expected suppressed side output, got %+v", q)
	}
	if q := EvaluateRoutineOutput("NO_REPLYgm", "side"); !q.Suppress {
		t.Fatalf("fused NO_REPLYgm should suppress, got %+v", q)
	}
	// Inside fenced code block -> real content, MUST NOT suppress.
	if q := EvaluateRoutineOutput("```\nroutine_no_update\n```", "main"); q.Suppress {
		t.Fatalf("fenced code block must not suppress, got %+v", q)
	}
	// Prose mentioning marker -> MUST NOT suppress.
	if q := EvaluateRoutineOutput("User asked why routine_no_update fired", "main"); q.Suppress {
		t.Fatalf("prose must not suppress, got %+v", q)
	}
	// Identifier with underscore -> MUST NOT suppress.
	if q := EvaluateRoutineOutput("NO_REPLY_TOKEN", "main"); q.Suppress {
		t.Fatalf("NO_REPLY_TOKEN identifier must not suppress, got %+v", q)
	}
	p := EvaluateRoutineOutput("2 PRs failed CI", "side")
	if p.Suppress || p.ThreadScope != ThreadScopeSide {
		t.Fatalf("expected published side output, got %+v", p)
	}
}
