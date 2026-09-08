package capability

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// ApprovalState per F4 design (mirrors schema CHECK constraint).
type ApprovalState string

const (
	ApprovalPending  ApprovalState = "pending"
	ApprovalApproved ApprovalState = "approved"
	ApprovalDenied   ApprovalState = "denied"
	ApprovalExpired  ApprovalState = "expired"
)

// Terminal reports whether the state is final (cannot be changed).
func (s ApprovalState) Terminal() bool {
	return s == ApprovalApproved || s == ApprovalDenied || s == ApprovalExpired
}

// Approval is the in-memory representation of an approvals row.
type Approval struct {
	ID             string
	TaskID         string
	RunID          string
	PrincipalID    string
	WorkspaceID    string
	Action         string
	RiskClass      RiskClass
	Payload        map[string]any
	State          ApprovalState
	DecisionBy     string
	DecisionAt     time.Time
	DecisionReason string
	ExpiresAt      time.Time
	CreatedAt      time.Time
}

// Approve transitions Pending → Approved. Errors on terminal state or expired.
func (a *Approval) Approve(by, reason string, _ context.Context) error {
	if a.State.Terminal() {
		return fmt.Errorf("approval %s already in terminal state %q", a.ID, a.State)
	}
	if a.State == ApprovalExpired || (!a.ExpiresAt.IsZero() && a.ExpiresAt.Before(time.Now())) {
		a.State = ApprovalExpired
		return errors.New("approval has expired")
	}
	a.State = ApprovalApproved
	a.DecisionBy = by
	a.DecisionReason = reason
	a.DecisionAt = time.Now()
	return nil
}

// Deny transitions Pending → Denied. Same constraints as Approve.
func (a *Approval) Deny(by, reason string, _ context.Context) error {
	if a.State.Terminal() {
		return fmt.Errorf("approval %s already in terminal state %q", a.ID, a.State)
	}
	if a.State == ApprovalExpired || (!a.ExpiresAt.IsZero() && a.ExpiresAt.Before(time.Now())) {
		a.State = ApprovalExpired
		return errors.New("approval has expired")
	}
	a.State = ApprovalDenied
	a.DecisionBy = by
	a.DecisionReason = reason
	a.DecisionAt = time.Now()
	return nil
}

// MarkExpiredIfDue is called on read to lazily expire stale entries.
func (a *Approval) MarkExpiredIfDue() {
	if a.State == ApprovalPending && !a.ExpiresAt.IsZero() && a.ExpiresAt.Before(time.Now()) {
		a.State = ApprovalExpired
	}
}
