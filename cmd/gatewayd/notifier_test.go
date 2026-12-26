package main

import (
	"context"
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/capability"
)

type spyApprovalNotifier struct {
	events []string
}

func (s *spyApprovalNotifier) Send(_ context.Context, wsID, event string, _ []byte) error {
	s.events = append(s.events, wsID+":"+event)
	return nil
}

func TestLevelAwareNotifierLevelsAndPresence(t *testing.T) {
	// 1. Deduplication when away
	spy := &spyApprovalNotifier{}
	n := &levelAwareNotifier{
		inner: spy,
		reg:   approval.NewNotificationRegistry(),
	}
	body := []byte(`{"approval_id":"apr_1","approver":"agt_1","risk_class":"read"}`)
	if err := n.Send(context.Background(), "ws_1", "approval.pending", body); err != nil {
		t.Fatalf("first send failed: %v", err)
	}
	if err := n.Send(context.Background(), "ws_1", "approval.pending", body); err != nil {
		t.Fatalf("second send failed: %v", err)
	}
	if len(spy.events) != 1 {
		t.Fatalf("expected deduplication to deliver once, got %v", spy.events)
	}

	// 2. 'muted' suppresses normal events, allows emergency/escalation
	spyMuted := &spyApprovalNotifier{}
	nMuted := &levelAwareNotifier{
		inner:    spyMuted,
		getLevel: func(context.Context, string) (string, error) { return "muted", nil },
	}
	_ = nMuted.Send(context.Background(), "ws_1", "approval.pending", body)
	if len(spyMuted.events) != 0 {
		t.Fatalf("muted should suppress normal notification, got %v", spyMuted.events)
	}
	_ = nMuted.Send(context.Background(), "ws_1", "approval.escalated", []byte(`{"approval_id":"apr_2","emergency":true}`))
	if len(spyMuted.events) != 1 {
		t.Fatalf("muted should allow emergency/escalation, got %v", spyMuted.events)
	}

	// 3. 'mentions' suppresses low-risk non-mention, allows write.shared or @mention
	spyMentions := &spyApprovalNotifier{}
	nMentions := &levelAwareNotifier{
		inner:    spyMentions,
		getLevel: func(context.Context, string) (string, error) { return "mentions", nil },
	}
	_ = nMentions.Send(context.Background(), "ws_1", "approval.pending", []byte(`{"approval_id":"apr_3","risk_class":"read"}`))
	if len(spyMentions.events) != 0 {
		t.Fatalf("mentions should suppress low-risk info notification, got %v", spyMentions.events)
	}
	_ = nMentions.Send(context.Background(), "ws_1", "approval.pending", []byte(`{"approval_id":"apr_4","risk_class":"write.shared"}`))
	_ = nMentions.Send(context.Background(), "ws_1", "approval.pending", []byte(`{"approval_id":"apr_4b","risk_class":"destructive"}`))
	_ = nMentions.Send(context.Background(), "ws_1", "approval.pending", []byte(`{"approval_id":"apr_5","text":"please review @alice"}`))
	if len(spyMentions.events) != 3 {
		t.Fatalf("mentions should allow write.shared, destructive & @mention, got %v", spyMentions.events)
	}

	// 4. Online presence suppresses away-only notification via NotificationRegistry
	spyOnline := &spyApprovalNotifier{}
	nOnline := &levelAwareNotifier{
		inner:       spyOnline,
		reg:         approval.NewNotificationRegistry(),
		getLevel:    func(context.Context, string) (string, error) { return "all", nil },
		getPresence: func(context.Context, string) (string, bool, error) { return "online", true, nil },
	}
	_ = nOnline.Send(context.Background(), "ws_1", "approval.pending", []byte(`{"approval_id":"apr_6","approver":"usr_online"}`))
	if len(spyOnline.events) != 0 {
		t.Fatalf("online presence should suppress away notification, got %v", spyOnline.events)
	}
}

type fakePermApprovalStore struct {
	created []capability.Approval
	err     error
}

func (f *fakePermApprovalStore) Create(_ context.Context, a capability.Approval) error {
	if f.err != nil {
		return f.err
	}
	f.created = append(f.created, a)
	return nil
}
func (f *fakePermApprovalStore) Get(_ context.Context, _ string) (capability.Approval, error) {
	return capability.Approval{}, errors.New("not found")
}
func (f *fakePermApprovalStore) List(_ context.Context, _ capability.ApprovalState, _ string) ([]capability.Approval, error) {
	return nil, nil
}
func (f *fakePermApprovalStore) Update(_ context.Context, _ capability.Approval) error { return nil }

func TestACPPermissionRiskClassMappingAndFailClosed(t *testing.T) {
	// 1. risk_class="read" maps to RiskWriteLocal ("write.local") per 0007 CHECK constraint.
	store := &fakePermApprovalStore{}
	var replies []string
	replyFn := func(_ context.Context, subj, reqID, aprID, decision, _, _ string) error {
		replies = append(replies, subj+":"+reqID+":"+aprID+":"+decision)
		return nil
	}
	handleACPPermissionRequest(context.Background(), store, nil, replyFn, struct {
		RequestID    string           `json:"request_id"`
		RunID        string           `json:"run_id"`
		WorkspaceID  string           `json:"workspace_id"`
		NodeID       string           `json:"node_id"`
		PrincipalID  string           `json:"principal_id"`
		ToolTitle    string           `json:"tool_title"`
		ToolKind     string           `json:"tool_kind"`
		RiskClass    string           `json:"risk_class"`
		Question     map[string]any   `json:"question,omitempty"`
		Options      []map[string]any `json:"options,omitempty"`
		ReplySubject string           `json:"reply_subject"`
		TimeoutMS    int              `json:"timeout_ms,omitempty"`
	}{
		RequestID:    "perm_read_1",
		RunID:        "run_1",
		WorkspaceID:  "ws_1",
		NodeID:       "node_1",
		ToolTitle:    "Read",
		RiskClass:    "read",
		ReplySubject: "aegis.v1.ws_1.run.run_1.permission.reply.perm_read_1",
	})
	if len(store.created) != 1 {
		t.Fatalf("expected 1 created approval, got %d", len(store.created))
	}
	if store.created[0].RiskClass != capability.RiskWriteLocal {
		t.Fatalf("expected RiskWriteLocal for read tool, got %q", store.created[0].RiskClass)
	}
	if orig, _ := store.created[0].Payload["original_risk_class"].(string); orig != "read" {
		t.Fatalf("expected original_risk_class=read preserved, got %q", orig)
	}
	if len(replies) != 0 {
		t.Fatalf("expected no fail-closed reply on success, got %v", replies)
	}

	// 2. Non-conflict Create error immediately fails closed with deny reply.
	failStore := &fakePermApprovalStore{err: errors.New("postgres connection refused")}
	handleACPPermissionRequest(context.Background(), failStore, nil, replyFn, struct {
		RequestID    string           `json:"request_id"`
		RunID        string           `json:"run_id"`
		WorkspaceID  string           `json:"workspace_id"`
		NodeID       string           `json:"node_id"`
		PrincipalID  string           `json:"principal_id"`
		ToolTitle    string           `json:"tool_title"`
		ToolKind     string           `json:"tool_kind"`
		RiskClass    string           `json:"risk_class"`
		Question     map[string]any   `json:"question,omitempty"`
		Options      []map[string]any `json:"options,omitempty"`
		ReplySubject string           `json:"reply_subject"`
		TimeoutMS    int              `json:"timeout_ms,omitempty"`
	}{
		RequestID:    "perm_fail_1",
		RunID:        "run_1",
		WorkspaceID:  "ws_1",
		NodeID:       "node_1",
		ToolTitle:    "Bash",
		RiskClass:    "write.shared",
		ReplySubject: "aegis.v1.ws_1.run.run_1.permission.reply.perm_fail_1",
	})
	if len(replies) != 1 || replies[0] != "aegis.v1.ws_1.run.run_1.permission.reply.perm_fail_1:perm_fail_1:apr_perm_fail_1:deny" {
		t.Fatalf("expected immediate fail-closed deny reply, got %v", replies)
	}
}
