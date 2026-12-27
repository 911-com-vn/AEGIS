package opsrunner

import (
	"context"
	"errors"
	"testing"
)

type fakeOpsDeps struct {
	records       []string
	notifications []string
	audits        []string
	approve       bool
}

func (f *fakeOpsDeps) WriteRecord(_ context.Context, _, table string, _ map[string]any) (string, error) {
	id := "wrec_" + table
	f.records = append(f.records, id)
	return id, nil
}

func (f *fakeOpsDeps) CheckApproval(context.Context, string, string, string, string) (bool, string, error) {
	return f.approve, "apr_ops_1", nil
}

func (f *fakeOpsDeps) SendNotification(_ context.Context, _, _, msg string) error {
	f.notifications = append(f.notifications, msg)
	return nil
}

func (f *fakeOpsDeps) Record(_ context.Context, _, _, _, action, _, _ string) error {
	f.audits = append(f.audits, action)
	return nil
}

func TestRunnerBlocksOnApprovalAndRunsWhenApproved(t *testing.T) {
	plan := Plan{
		RunID:       "run_ops_1",
		WorkspaceID: "ws_ops",
		PrincipalID: "usr_ops",
		Steps: []Step{
			{ID: "s1", Kind: StepRecordWrite, Table: "orders", Payload: map[string]any{"total": 100}},
			{ID: "s2", Kind: StepApprovalGate, Message: "Approve refund"},
			{ID: "s3", Kind: StepNotify, Message: "Refund processed"},
		},
	}

	// Unapproved gate stops before step 3.
	deps := &fakeOpsDeps{approve: false}
	r := &Runner{Records: deps, Approvals: deps, Notifier: deps, Audit: deps}
	res, err := r.Execute(context.Background(), plan)
	if !errors.Is(err, ErrApprovalRequired) {
		t.Fatalf("expected ErrApprovalRequired, got %v", err)
	}
	if len(res) != 2 || res[1].Status != "awaiting_approval" || len(deps.notifications) != 0 {
		t.Fatalf("expected pause before notify, got res=%+v notifs=%v", res, deps.notifications)
	}

	// Approved gate runs all 3 steps and logs audit events.
	deps2 := &fakeOpsDeps{approve: true}
	r2 := &Runner{Records: deps2, Approvals: deps2, Notifier: deps2, Audit: deps2}
	res2, err := r2.Execute(context.Background(), plan)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(res2) != 3 || len(deps2.notifications) != 1 || len(deps2.audits) != 3 {
		t.Fatalf("unexpected approved execution: res=%+v notifs=%v audits=%v", res2, deps2.notifications, deps2.audits)
	}
}
