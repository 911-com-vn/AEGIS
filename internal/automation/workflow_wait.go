package automation

import "time"

// F17-Δ9 #67: Workflow wait recipe evaluation (satisfied | timeout | waiting).

type WorkflowWaitRecipe struct {
	StartedAt time.Time
	Timeout   time.Duration
	Satisfied bool
	Cancelled bool
}

func EvaluateWorkflowWait(w WorkflowWaitRecipe, now time.Time) string {
	if w.Cancelled {
		return "cancelled"
	}
	if w.Satisfied {
		return "satisfied"
	}
	if w.Timeout > 0 && now.Sub(w.StartedAt) >= w.Timeout {
		return "timeout"
	}
	return "waiting"
}
