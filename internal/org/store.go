package org

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store persists workspace memberships, teams, and team members.
type Store interface {
	ListMembers(ctx context.Context, workspaceID string) ([]WorkspaceMembership, error)
	UpsertMember(ctx context.Context, m WorkspaceMembership) (WorkspaceMembership, error)
	RemoveMember(ctx context.Context, workspaceID, principalID string) error

	ListTeams(ctx context.Context, workspaceID string, includeArchived bool) ([]Team, error)
	CreateTeam(ctx context.Context, t Team) (Team, error)
	UpdateTeam(ctx context.Context, workspaceID, teamID, name, description, visibility string) (Team, error)
	ArchiveTeam(ctx context.Context, workspaceID, teamID string) error

	ListTeamMembers(ctx context.Context, workspaceID, teamID string) ([]TeamMember, error)
	UpsertTeamMember(ctx context.Context, tm TeamMember) (TeamMember, error)
	RemoveTeamMember(ctx context.Context, workspaceID, teamID, principalID string) error
}

// MemoryStore is the standalone/in-memory fallback when Postgres is unset.
type MemoryStore struct {
	mu          sync.RWMutex
	members     map[string]WorkspaceMembership // ws|principalID -> membership
	teams       map[string]Team                // teamID -> team
	teamMembers map[string]TeamMember          // teamID|principalID -> teamMember
}

func NewMemoryStore() *MemoryStore {
	return &MemoryStore{
		members:     map[string]WorkspaceMembership{},
		teams:       map[string]Team{},
		teamMembers: map[string]TeamMember{},
	}
}

func (s *MemoryStore) ListMembers(_ context.Context, workspaceID string) ([]WorkspaceMembership, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]WorkspaceMembership, 0)
	for _, m := range s.members {
		if m.WorkspaceID == workspaceID {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PrincipalID < out[j].PrincipalID })
	return out, nil
}

func (s *MemoryStore) activeOwnerCountLocked(workspaceID, excludePrincipalID string) int {
	n := 0
	for _, m := range s.members {
		if m.WorkspaceID == workspaceID && m.Role == RoleOwner && m.Status == StatusActive && m.PrincipalID != excludePrincipalID {
			n++
		}
	}
	return n
}

func (s *MemoryStore) UpsertMember(_ context.Context, m WorkspaceMembership) (WorkspaceMembership, error) {
	m.WorkspaceID = strings.TrimSpace(m.WorkspaceID)
	m.PrincipalID = strings.TrimSpace(m.PrincipalID)
	if m.PrincipalKind == "" {
		if strings.HasPrefix(m.PrincipalID, "agt_") {
			m.PrincipalKind = "agent"
		} else {
			m.PrincipalKind = "human"
		}
	}
	if m.Role == "" {
		m.Role = RoleOperator
	}
	if m.Status == "" {
		m.Status = StatusActive
	}
	if m.WorkspaceID == "" || m.PrincipalID == "" || !ValidPrincipalKind(m.PrincipalKind) || !ValidWorkspaceRole(m.Role) || !ValidMembershipStatus(m.Status) {
		return WorkspaceMembership{}, fmt.Errorf("%w: invalid membership fields", ErrInvalidInput)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	key := m.WorkspaceID + "|" + m.PrincipalID
	now := time.Now().UTC()
	if existing, ok := s.members[key]; ok {
		wasActiveOwner := existing.Role == RoleOwner && existing.Status == StatusActive
		willBeActiveOwner := m.Role == RoleOwner && m.Status == StatusActive
		if wasActiveOwner && !willBeActiveOwner && s.activeOwnerCountLocked(m.WorkspaceID, m.PrincipalID) == 0 {
			return WorkspaceMembership{}, ErrLastOwnerRequired
		}
		existing.Role = m.Role
		existing.Status = m.Status
		existing.PrincipalKind = m.PrincipalKind
		if m.AddedBy != "" {
			existing.AddedBy = m.AddedBy
		}
		existing.UpdatedAt = now
		s.members[key] = existing
		return existing, nil
	}
	if m.ID == "" {
		m.ID = newID("wsm")
	}
	m.CreatedAt = now
	m.UpdatedAt = now
	s.members[key] = m
	return m, nil
}

func (s *MemoryStore) RemoveMember(_ context.Context, workspaceID, principalID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := workspaceID + "|" + principalID
	existing, ok := s.members[key]
	if !ok {
		return ErrNotFound
	}
	if existing.Role == RoleOwner && existing.Status == StatusActive && s.activeOwnerCountLocked(workspaceID, principalID) == 0 {
		return ErrLastOwnerRequired
	}
	delete(s.members, key)
	return nil
}

func (s *MemoryStore) ListTeams(_ context.Context, workspaceID string, includeArchived bool) ([]Team, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Team, 0)
	for _, t := range s.teams {
		if t.WorkspaceID != workspaceID {
			continue
		}
		if !includeArchived && t.ArchivedAt != nil {
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (s *MemoryStore) CreateTeam(_ context.Context, t Team) (Team, error) {
	t.WorkspaceID = strings.TrimSpace(t.WorkspaceID)
	t.Name = strings.TrimSpace(t.Name)
	t.Slug = NormalizeSlug(t.Slug)
	if t.Slug == "" {
		t.Slug = NormalizeSlug(t.Name)
	}
	if t.DefaultResourceVisibility == "" {
		t.DefaultResourceVisibility = VisibilityTeamPrivate
	}
	if t.WorkspaceID == "" || t.Name == "" || !ValidSlug(t.Slug) || !ValidTeamVisibility(t.DefaultResourceVisibility) {
		return Team{}, fmt.Errorf("%w: invalid team fields", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, existing := range s.teams {
		if existing.WorkspaceID == t.WorkspaceID && existing.Slug == t.Slug && existing.ArchivedAt == nil {
			return Team{}, ErrDuplicateSlug
		}
	}
	now := time.Now().UTC()
	if t.ID == "" {
		t.ID = newID("team")
	}
	if t.DeptID == "" {
		t.DeptID = "dpt_" + strings.ReplaceAll(t.Slug, "-", "_")
	}
	t.CreatedAt = now
	t.UpdatedAt = now
	s.teams[t.ID] = t
	return t, nil
}

func (s *MemoryStore) UpdateTeam(_ context.Context, workspaceID, teamID, name, description, visibility string) (Team, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.teams[teamID]
	if !ok || t.WorkspaceID != workspaceID {
		return Team{}, ErrNotFound
	}
	if strings.TrimSpace(name) != "" {
		t.Name = strings.TrimSpace(name)
	}
	if description != "" {
		t.Description = strings.TrimSpace(description)
	}
	if strings.TrimSpace(visibility) != "" {
		if !ValidTeamVisibility(visibility) {
			return Team{}, fmt.Errorf("%w: invalid visibility", ErrInvalidInput)
		}
		t.DefaultResourceVisibility = strings.TrimSpace(visibility)
	}
	t.UpdatedAt = time.Now().UTC()
	s.teams[teamID] = t
	return t, nil
}

func (s *MemoryStore) ArchiveTeam(_ context.Context, workspaceID, teamID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.teams[teamID]
	if !ok || t.WorkspaceID != workspaceID {
		return ErrNotFound
	}
	now := time.Now().UTC()
	t.ArchivedAt = &now
	t.UpdatedAt = now
	s.teams[teamID] = t
	return nil
}

func (s *MemoryStore) ListTeamMembers(_ context.Context, workspaceID, teamID string) ([]TeamMember, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.teams[teamID]
	if !ok || t.WorkspaceID != workspaceID {
		return nil, ErrNotFound
	}
	out := make([]TeamMember, 0)
	for _, tm := range s.teamMembers {
		if tm.TeamID == teamID && tm.WorkspaceID == workspaceID {
			out = append(out, tm)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PrincipalID < out[j].PrincipalID })
	return out, nil
}

func (s *MemoryStore) UpsertTeamMember(_ context.Context, tm TeamMember) (TeamMember, error) {
	tm.WorkspaceID = strings.TrimSpace(tm.WorkspaceID)
	tm.TeamID = strings.TrimSpace(tm.TeamID)
	tm.PrincipalID = strings.TrimSpace(tm.PrincipalID)
	if tm.PrincipalKind == "" {
		if strings.HasPrefix(tm.PrincipalID, "agt_") {
			tm.PrincipalKind = "agent"
		} else {
			tm.PrincipalKind = "human"
		}
	}
	if tm.Role == "" {
		tm.Role = TeamRoleMember
	}
	if tm.WorkspaceID == "" || tm.TeamID == "" || tm.PrincipalID == "" || !ValidPrincipalKind(tm.PrincipalKind) || !ValidTeamRole(tm.Role) {
		return TeamMember{}, fmt.Errorf("%w: invalid team member fields", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.teams[tm.TeamID]
	if !ok || t.WorkspaceID != tm.WorkspaceID {
		return TeamMember{}, ErrNotFound
	}
	key := tm.TeamID + "|" + tm.PrincipalID
	if existing, exists := s.teamMembers[key]; exists {
		existing.Role = tm.Role
		s.teamMembers[key] = existing
		return existing, nil
	}
	if tm.ID == "" {
		tm.ID = newID("tm")
	}
	tm.CreatedAt = time.Now().UTC()
	s.teamMembers[key] = tm
	return tm, nil
}

func (s *MemoryStore) RemoveTeamMember(_ context.Context, workspaceID, teamID, principalID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := teamID + "|" + principalID
	tm, ok := s.teamMembers[key]
	if !ok || tm.WorkspaceID != workspaceID {
		return ErrNotFound
	}
	delete(s.teamMembers, key)
	return nil
}
