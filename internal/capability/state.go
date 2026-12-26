package capability

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	CommandHash    string
	Nonce          string
	AuthorityChain []string
	DecisionBy     string
	DecisionAt     time.Time
	DecisionReason string
	ExpiresAt      time.Time
	CreatedAt      time.Time
}

// EffectiveAuthorityChain returns AuthorityChain when populated, otherwise a
// single-element slice containing PrincipalID (or nil if both are empty).
func (a Approval) EffectiveAuthorityChain() []string {
	if len(a.AuthorityChain) > 0 {
		out := make([]string, 0, len(a.AuthorityChain))
		for _, id := range a.AuthorityChain {
			if id != "" {
				out = append(out, id)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if a.PrincipalID != "" {
		return []string{a.PrincipalID}
	}
	return nil
}

// ComputeCommandHash computes a deterministic SHA-256 hex digest over the
// canonical approval request fields (A2 / §9.3). Go's encoding/json sorts map
// keys recursively, yielding a stable canonical encoding.
func ComputeCommandHash(a Approval) string {
	payload := a.Payload
	if payload == nil {
		payload = map[string]any{}
	}
	canon, err := json.Marshal(struct {
		Action      string         `json:"action"`
		WorkspaceID string         `json:"workspace_id"`
		RiskClass   RiskClass      `json:"risk_class"`
		Payload     map[string]any `json:"payload"`
	}{
		Action:      a.Action,
		WorkspaceID: a.WorkspaceID,
		RiskClass:   a.RiskClass,
		Payload:     payload,
	})
	if err != nil {
		sum := sha256.Sum256([]byte(a.Action + "|" + a.WorkspaceID + "|" + string(a.RiskClass)))
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256(canon)
	return hex.EncodeToString(sum[:])
}

// EnsureBinding populates CommandHash, Nonce, and AuthorityChain if missing.
func (a *Approval) EnsureBinding() {
	if a == nil {
		return
	}
	if a.CommandHash == "" {
		a.CommandHash = ComputeCommandHash(*a)
	}
	if a.Nonce == "" {
		var buf [16]byte
		if _, err := rand.Read(buf[:]); err == nil {
			a.Nonce = hex.EncodeToString(buf[:])
		}
	}
	if len(a.AuthorityChain) == 0 && a.PrincipalID != "" {
		a.AuthorityChain = []string{a.PrincipalID}
	}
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
