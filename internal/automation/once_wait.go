package automation

import "time"

// F17-Δ9 #26: Once-wait retryable start failure tracking & auto-cleanup.

type OnceWaitRecord struct {
	ID            string
	DueAt         time.Time
	Attempts      int
	MaxAttempts   int
	Finished      bool
	LastRetryable bool
}

func EvaluateOnceWait(r OnceWaitRecord, now time.Time) string {
	if r.Finished {
		return "cleanup"
	}
	if r.Attempts == 0 && !r.DueAt.After(now) {
		return "run"
	}
	if r.LastRetryable && r.Attempts < r.MaxAttempts {
		return "retry"
	}
	if r.Attempts >= r.MaxAttempts {
		return "cleanup"
	}
	return "wait"
}
