package org

import (
	"context"
	"errors"
	"testing"
)

func TestHierarchy_CycleGuardAndChainOfCommand(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryHierarchyStore()

	// CEO -> VP -> Dev
	if _, err := st.SetManager(ctx, "ws_1", "usr_vp", "usr_ceo", "usr_ceo"); err != nil {
		t.Fatalf("set vp->ceo: %v", err)
	}
	if _, err := st.SetManager(ctx, "ws_1", "agt_dev", "usr_vp", "usr_ceo"); err != nil {
		t.Fatalf("set dev->vp: %v", err)
	}

	// Self-report -> ErrOrgCycle
	if _, err := st.SetManager(ctx, "ws_1", "usr_ceo", "usr_ceo", "usr_ceo"); !errors.Is(err, ErrOrgCycle) {
		t.Fatalf("expected ErrOrgCycle on self-report, got %v", err)
	}
	// Cycle ceo -> dev -> vp -> ceo -> ErrOrgCycle
	if _, err := st.SetManager(ctx, "ws_1", "usr_ceo", "agt_dev", "usr_ceo"); !errors.Is(err, ErrOrgCycle) {
		t.Fatalf("expected ErrOrgCycle on cycle, got %v", err)
	}

	chart, err := st.GetOrgChart(ctx, "ws_1")
	if err != nil {
		t.Fatalf("get org chart: %v", err)
	}
	if len(chart.Roots) != 1 || chart.Roots[0] != "usr_ceo" {
		t.Fatalf("expected root [usr_ceo], got %v", chart.Roots)
	}
	chain := chart.ChainOfCommand["agt_dev"]
	if len(chain) != 2 || chain[0] != "usr_vp" || chain[1] != "usr_ceo" {
		t.Fatalf("expected chain [usr_vp usr_ceo], got %v", chain)
	}
}

func TestInvites_SingleUseAndAgentApproval(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryHierarchyStore()

	inv, rawToken, err := st.CreateInvite(ctx, WorkspaceInvite{
		WorkspaceID:      "ws_1",
		AllowedJoinTypes: "agent",
		DefaultRole:      RoleOperator,
		InvitedBy:        "usr_ceo",
	})
	if err != nil || rawToken == "" {
		t.Fatalf("create invite failed: %v", err)
	}

	// Accept as agent -> pending_approval
	jr, _, err := st.AcceptInvite(ctx, rawToken, AcceptInviteInput{
		RequestType: "agent",
		AgentName:   "Builder Bot",
	})
	if err != nil || jr.Status != "pending_approval" {
		t.Fatalf("expected pending_approval, got %+v err=%v", jr, err)
	}

	// Replay same token -> ErrInviteInvalid
	if _, _, err := st.AcceptInvite(ctx, rawToken, AcceptInviteInput{RequestType: "agent"}); !errors.Is(err, ErrInviteInvalid) {
		t.Fatalf("expected ErrInviteInvalid on replay, got %v", err)
	}

	// Approve -> returns one-time claim secret
	approved, claimSecret, err := st.ReviewJoinRequest(ctx, "ws_1", jr.ID, true, "usr_ceo")
	if err != nil || approved.Status != "approved" || claimSecret == "" {
		t.Fatalf("expected approved with claim secret, got %+v secret=%q err=%v", approved, claimSecret, err)
	}
	_ = inv
}
