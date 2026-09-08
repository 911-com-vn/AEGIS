package gateway

import (
	"context"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
)

func TestApprovalPendingCanBeApproved(t *testing.T) {
	now := time.Now()
	a := capability.Approval{
		ID:           "apr_001",
		PrincipalID:  "usr_test",
		WorkspaceID:  "ws_test",
		Action:       "git.push",
		RiskClass:    capability.RiskWriteShared,
		State:        capability.ApprovalPending,
		ExpiresAt:    now.Add(1 * time.Hour),
	}
	if err := a.Approve("usr_reviewer", "lgtm", context.Background()); err != nil {
		t.Fatalf("Approve: %v", err)
	}
	if a.State != capability.ApprovalApproved {
		t.Errorf("state: got %q", a.State)
	}
	if a.DecisionBy != "usr_reviewer" {
		t.Errorf("decision_by: got %q", a.DecisionBy)
	}
	if a.DecisionReason != "lgtm" {
		t.Errorf("reason: got %q", a.DecisionReason)
	}
}

func TestApprovalApprovedCannotBeChanged(t *testing.T) {
	a := capability.Approval{State: capability.ApprovalApproved}
	if err := a.Deny("usr_x", "no", context.Background()); err == nil {
		t.Error("expected error: terminal state cannot be changed")
	}
}

func TestApprovalExpiredCannotBeApproved(t *testing.T) {
	a := capability.Approval{
		State:     capability.ApprovalPending,
		ExpiresAt: time.Now().Add(-1 * time.Hour),
	}
	if err := a.Approve("usr_x", "lgtm", context.Background()); err == nil {
		t.Error("expected error: expired approval cannot be approved")
	}
}
