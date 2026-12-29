package approval

import (
	"errors"
	"testing"
	"time"
)

func TestHITLFormHumanOnlyApprovalAndExpiry(t *testing.T) {
	now := time.Unix(1000, 0)
	f := HITLForm{
		ID:          "form_1",
		WorkspaceID: "ws_1",
		ApprovalID:  "apr_1",
		Channel:     ChannelIM,
		Provider:    "slack",
		ExpiresAt:   now.Add(time.Minute),
	}
	if err := f.Validate(); err != nil {
		t.Fatalf("validate failed: %v", err)
	}
	if err := f.SubmitResponse("agent", map[string]any{"approve": true}, now); !errors.Is(err, ErrHITLAgentForbidden) {
		t.Fatalf("expected agent forbidden on approval HITL form, got %v", err)
	}
	if err := f.SubmitResponse("human", map[string]any{"approve": true}, now.Add(2*time.Minute)); !errors.Is(err, ErrHITLExpired) {
		t.Fatalf("expected expired error, got %v", err)
	}
	f.Status = "pending"
	if err := f.SubmitResponse("human", map[string]any{"approve": true}, now); err != nil || f.Status != "submitted" {
		t.Fatalf("expected human submit success, got status=%s err=%v", f.Status, err)
	}
}
