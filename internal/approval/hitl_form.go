package approval

import (
	"errors"
	"strings"
	"time"
)

// DF-23: Multi-channel structured HITL form contract (inspired by Dify
// core/human_input_v2/entities.py). Preserves N4/S7: agents may NEVER submit
// approval decisions via HITL forms.

type HITLChannel string

const (
	ChannelConsole HITLChannel = "console"
	ChannelWeb     HITLChannel = "web"
	ChannelEmail   HITLChannel = "email"
	ChannelIM      HITLChannel = "im"
)

var (
	ErrHITLInvalidChannel = errors.New("hitl_invalid_channel")
	ErrHITLAgentForbidden = errors.New("hitl_agent_cannot_submit_approval")
	ErrHITLExpired        = errors.New("hitl_form_expired")
)

type HITLForm struct {
	ID          string         `json:"id"`
	WorkspaceID string         `json:"workspace_id"`
	ApprovalID  string         `json:"approval_id,omitempty"`
	Channel     HITLChannel    `json:"channel"`
	Provider    string         `json:"provider"`
	Schema      map[string]any `json:"form_schema"`
	Response    map[string]any `json:"response_data,omitempty"`
	Status      string         `json:"status"` // pending | submitted | expired | cancelled
	ExpiresAt   time.Time      `json:"expires_at"`
}

func (f HITLForm) Validate() error {
	switch f.Channel {
	case ChannelConsole, ChannelWeb, ChannelEmail, ChannelIM:
	default:
		return ErrHITLInvalidChannel
	}
	if strings.TrimSpace(f.WorkspaceID) == "" || strings.TrimSpace(f.ID) == "" {
		return errors.New("hitl_missing_identifiers")
	}
	return nil
}

// SubmitResponse enforces human-only submission for approval-linked forms (N4/S7).
func (f *HITLForm) SubmitResponse(actorKind string, data map[string]any, now time.Time) error {
	if f.ApprovalID != "" && strings.EqualFold(actorKind, "agent") {
		return ErrHITLAgentForbidden
	}
	if !f.ExpiresAt.IsZero() && now.After(f.ExpiresAt) {
		f.Status = "expired"
		return ErrHITLExpired
	}
	f.Response = data
	f.Status = "submitted"
	return nil
}
