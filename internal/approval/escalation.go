// Package approval — Escalation engine (F5 Task 4, design D4)
//
// Three-stage chain: T+1h reminder → T+4h manager (workspace on_call)
//                   → T+24h auto-deny (terminal; emits F7 run.cancel).
//
// NextStage is a pure function over (base, current, now). The worker
// (Task 6) drives it on a ticker; idempotent — safe to call repeatedly.
package approval

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/audit"
)

// Stage is the current escalation level of a Pending approval.
type Stage string

const (
	// StageReminder — initial; fires reminder email at T+1h.
	StageReminder Stage = "reminder"
	// StageManager — escalates to workspace on_call at T+4h.
	StageManager Stage = "manager"
	// StageAutoDeny — terminal; T+24h → audit + F7 run.cancel.
	StageAutoDeny Stage = "auto_deny"
)

// EscalationEngine owns the stage transition policy.
// It is stateless beyond the injected Ledger + Notifier; the worker
// holds the runtime ticker (Task 6).
type EscalationEngine struct {
	ledger   audit.Ledger
	notifier Notifier
}

func NewEscalationEngine(ledger audit.Ledger, notifier Notifier) *EscalationEngine {
	return &EscalationEngine{ledger: ledger, notifier: notifier}
}

// NextStage returns the next stage for a Pending approval given the
// approval's base (createdAt) and the current time.
//
//   - T < 4h  : stays at StageReminder (1h reminder has fired; not yet at 4h boundary)
//   - T ≥ 4h  : StageReminder → StageManager
//   - T ≥ 24h : any non-terminal → StageAutoDeny
//
// StageAutoDeny is terminal — NextStage never advances past it.
func (e *EscalationEngine) NextStage(_ context.Context, base time.Time, current Stage, now time.Time) Stage {
	elapsed := now.Sub(base)
	if elapsed < 0 {
		elapsed = 0
	}
	switch current {
	case StageReminder:
		if elapsed >= 24*time.Hour {
			return StageAutoDeny
		}
		if elapsed >= 4*time.Hour {
			return StageManager
		}
		return StageReminder
	case StageManager:
		if elapsed >= 24*time.Hour {
			return StageAutoDeny
		}
		return StageManager
	case StageAutoDeny:
		return StageAutoDeny
	default:
		// Unknown stage — reset to reminder (defensive).
		return StageReminder
	}
}
