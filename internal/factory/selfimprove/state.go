package selfimprove

// Proposal statuses (0021 CHECK constraint).
const (
	StatusQueued     = "queued"
	StatusRunning    = "running"
	StatusEvaluating = "evaluating"
	StatusProposed   = "proposed"
	StatusPROpened   = "pr_opened"
	StatusAccepted   = "accepted"
	StatusRejected   = "rejected"
	StatusExpired    = "expired"
	StatusFailed     = "failed"
	StatusCancelled  = "cancelled"
)

var transitions = map[string]map[string]bool{
	StatusQueued:     {StatusRunning: true, StatusFailed: true, StatusCancelled: true},
	StatusRunning:    {StatusEvaluating: true, StatusProposed: true, StatusPROpened: true, StatusFailed: true, StatusCancelled: true},
	StatusEvaluating: {StatusProposed: true, StatusPROpened: true, StatusFailed: true, StatusCancelled: true},
	StatusProposed:   {StatusAccepted: true, StatusRejected: true, StatusExpired: true, StatusCancelled: true},
	StatusPROpened:   {StatusAccepted: true, StatusRejected: true, StatusExpired: true, StatusCancelled: true},
}

// CanTransition enforces §4.1 state machine. Terminal states have no outgoing edges.
func CanTransition(from, to string) bool {
	return transitions[from][to]
}

// IsActive reports whether a proposal holds the (factory, worker) partial unique slot.
func IsActive(status string) bool {
	switch status {
	case StatusQueued, StatusRunning, StatusEvaluating, StatusProposed, StatusPROpened:
		return true
	default:
		return false
	}
}

// ReleasesFailures reports whether a terminal status frees claimed failures so
// the next tick can aggregate them again (§4.1). "accepted" keeps the claim.
func ReleasesFailures(status string) bool {
	switch status {
	case StatusRejected, StatusExpired, StatusFailed, StatusCancelled:
		return true
	default:
		return false
	}
}
