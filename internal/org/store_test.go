package org

import (
	"context"
	"errors"
	"testing"
)

func TestMemoryStore_MembershipsAndLastOwnerGuard(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()

	// Add first owner.
	m1, err := st.UpsertMember(ctx, WorkspaceMembership{
		WorkspaceID: "ws_alpha",
		PrincipalID: "usr_alice",
		Role:        RoleOwner,
		Status:      StatusActive,
	})
	if err != nil || m1.Role != RoleOwner || m1.PrincipalKind != "human" {
		t.Fatalf("unexpected m1: %+v err=%v", m1, err)
	}

	// Cannot demote or remove the last active owner.
	if _, err := st.UpsertMember(ctx, WorkspaceMembership{
		WorkspaceID: "ws_alpha",
		PrincipalID: "usr_alice",
		Role:        RoleOperator,
		Status:      StatusActive,
	}); !errors.Is(err, ErrLastOwnerRequired) {
		t.Fatalf("expected ErrLastOwnerRequired on demote, got %v", err)
	}
	if err := st.RemoveMember(ctx, "ws_alpha", "usr_alice"); !errors.Is(err, ErrLastOwnerRequired) {
		t.Fatalf("expected ErrLastOwnerRequired on remove, got %v", err)
	}

	// Add second owner -> now first owner can be demoted.
	if _, err := st.UpsertMember(ctx, WorkspaceMembership{
		WorkspaceID: "ws_alpha",
		PrincipalID: "usr_bob",
		Role:        RoleOwner,
		Status:      StatusActive,
	}); err != nil {
		t.Fatalf("add second owner: %v", err)
	}
	if _, err := st.UpsertMember(ctx, WorkspaceMembership{
		WorkspaceID: "ws_alpha",
		PrincipalID: "usr_alice",
		Role:        RoleAdmin,
		Status:      StatusActive,
	}); err != nil {
		t.Fatalf("demote alice with second owner present: %v", err)
	}

	list, err := st.ListMembers(ctx, "ws_alpha")
	if err != nil || len(list) != 2 {
		t.Fatalf("expected 2 members, got %d err=%v", len(list), err)
	}
}

func TestMemoryStore_TeamsAndMembers(t *testing.T) {
	ctx := context.Background()
	st := NewMemoryStore()

	team, err := st.CreateTeam(ctx, Team{
		WorkspaceID:               "ws_alpha",
		Slug:                      "platform-eng",
		Name:                      "Platform Engineering",
		DefaultResourceVisibility: VisibilityTeamPrivate,
	})
	if err != nil || team.DeptID != "dpt_platform_eng" {
		t.Fatalf("unexpected team: %+v err=%v", team, err)
	}

	// Duplicate slug rejected.
	if _, err := st.CreateTeam(ctx, Team{
		WorkspaceID: "ws_alpha",
		Slug:        "platform-eng",
		Name:        "Duplicate",
	}); !errors.Is(err, ErrDuplicateSlug) {
		t.Fatalf("expected ErrDuplicateSlug, got %v", err)
	}

	// Add human lead + agent member.
	if _, err := st.UpsertTeamMember(ctx, TeamMember{
		WorkspaceID: "ws_alpha",
		TeamID:      team.ID,
		PrincipalID: "usr_alice",
		Role:        TeamRoleLead,
	}); err != nil {
		t.Fatalf("add lead: %v", err)
	}
	if _, err := st.UpsertTeamMember(ctx, TeamMember{
		WorkspaceID: "ws_alpha",
		TeamID:      team.ID,
		PrincipalID: "agt_coder",
		Role:        TeamRoleMember,
	}); err != nil {
		t.Fatalf("add agent member: %v", err)
	}

	tms, err := st.ListTeamMembers(ctx, "ws_alpha", team.ID)
	if err != nil || len(tms) != 2 {
		t.Fatalf("expected 2 team members, got %d err=%v", len(tms), err)
	}

	// Archive hides from default list.
	if err := st.ArchiveTeam(ctx, "ws_alpha", team.ID); err != nil {
		t.Fatalf("archive team: %v", err)
	}
	active, _ := st.ListTeams(ctx, "ws_alpha", false)
	if len(active) != 0 {
		t.Fatalf("expected 0 active teams, got %d", len(active))
	}
}
