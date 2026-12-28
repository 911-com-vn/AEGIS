package org

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore implements Store against Postgres migrations 0053+.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func (s *PostgresStore) ListMembers(ctx context.Context, workspaceID string) ([]WorkspaceMembership, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, workspace_id, principal_kind, principal_id, role, status, added_by, created_at, updated_at
		FROM workspace_memberships
		WHERE workspace_id = $1
		ORDER BY principal_id ASC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]WorkspaceMembership, 0)
	for rows.Next() {
		var m WorkspaceMembership
		if err := rows.Scan(&m.ID, &m.WorkspaceID, &m.PrincipalKind, &m.PrincipalID, &m.Role, &m.Status, &m.AddedBy, &m.CreatedAt, &m.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertMember(ctx context.Context, m WorkspaceMembership) (WorkspaceMembership, error) {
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

	// Guard against demoting/suspending the last active owner.
	var curRole, curStatus string
	err := s.pool.QueryRow(ctx, `
		SELECT role, status FROM workspace_memberships
		WHERE workspace_id = $1 AND principal_id = $2
	`, m.WorkspaceID, m.PrincipalID).Scan(&curRole, &curStatus)
	if err == nil {
		if curRole == RoleOwner && curStatus == StatusActive && !(m.Role == RoleOwner && m.Status == StatusActive) {
			var otherOwners int
			_ = s.pool.QueryRow(ctx, `
				SELECT COUNT(*) FROM workspace_memberships
				WHERE workspace_id = $1 AND role = 'owner' AND status = 'active' AND principal_id <> $2
			`, m.WorkspaceID, m.PrincipalID).Scan(&otherOwners)
			if otherOwners == 0 {
				return WorkspaceMembership{}, ErrLastOwnerRequired
			}
		}
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return WorkspaceMembership{}, err
	}

	if m.ID == "" {
		m.ID = newID("wsm")
	}
	var saved WorkspaceMembership
	err = s.pool.QueryRow(ctx, `
		INSERT INTO workspace_memberships (id, workspace_id, principal_kind, principal_id, role, status, added_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (workspace_id, principal_kind, principal_id)
		DO UPDATE SET role = EXCLUDED.role, status = EXCLUDED.status, added_by = CASE WHEN EXCLUDED.added_by <> '' THEN EXCLUDED.added_by ELSE workspace_memberships.added_by END, updated_at = NOW()
		RETURNING id, workspace_id, principal_kind, principal_id, role, status, added_by, created_at, updated_at
	`, m.ID, m.WorkspaceID, m.PrincipalKind, m.PrincipalID, m.Role, m.Status, m.AddedBy).Scan(
		&saved.ID, &saved.WorkspaceID, &saved.PrincipalKind, &saved.PrincipalID, &saved.Role, &saved.Status, &saved.AddedBy, &saved.CreatedAt, &saved.UpdatedAt,
	)
	return saved, err
}

func (s *PostgresStore) RemoveMember(ctx context.Context, workspaceID, principalID string) error {
	var curRole, curStatus string
	err := s.pool.QueryRow(ctx, `
		SELECT role, status FROM workspace_memberships
		WHERE workspace_id = $1 AND principal_id = $2
	`, workspaceID, principalID).Scan(&curRole, &curStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if curRole == RoleOwner && curStatus == StatusActive {
		var otherOwners int
		_ = s.pool.QueryRow(ctx, `
			SELECT COUNT(*) FROM workspace_memberships
			WHERE workspace_id = $1 AND role = 'owner' AND status = 'active' AND principal_id <> $2
		`, workspaceID, principalID).Scan(&otherOwners)
		if otherOwners == 0 {
			return ErrLastOwnerRequired
		}
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM workspace_memberships WHERE workspace_id = $1 AND principal_id = $2`, workspaceID, principalID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListTeams(ctx context.Context, workspaceID string, includeArchived bool) ([]Team, error) {
	q := `
		SELECT id, workspace_id, slug, name, description, dept_id, default_resource_visibility, created_by, archived_at, created_at, updated_at
		FROM org_teams
		WHERE workspace_id = $1
	`
	if !includeArchived {
		q += ` AND archived_at IS NULL`
	}
	q += ` ORDER BY name ASC`
	rows, err := s.pool.Query(ctx, q, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]Team, 0)
	for rows.Next() {
		var t Team
		if err := rows.Scan(&t.ID, &t.WorkspaceID, &t.Slug, &t.Name, &t.Description, &t.DeptID, &t.DefaultResourceVisibility, &t.CreatedBy, &t.ArchivedAt, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateTeam(ctx context.Context, t Team) (Team, error) {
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
	if t.ID == "" {
		t.ID = newID("team")
	}
	if t.DeptID == "" {
		t.DeptID = "dpt_" + strings.ReplaceAll(t.Slug, "-", "_")
	}
	var saved Team
	err := s.pool.QueryRow(ctx, `
		INSERT INTO org_teams (id, workspace_id, slug, name, description, dept_id, default_resource_visibility, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, workspace_id, slug, name, description, dept_id, default_resource_visibility, created_by, archived_at, created_at, updated_at
	`, t.ID, t.WorkspaceID, t.Slug, t.Name, t.Description, t.DeptID, t.DefaultResourceVisibility, t.CreatedBy).Scan(
		&saved.ID, &saved.WorkspaceID, &saved.Slug, &saved.Name, &saved.Description, &saved.DeptID, &saved.DefaultResourceVisibility, &saved.CreatedBy, &saved.ArchivedAt, &saved.CreatedAt, &saved.UpdatedAt,
	)
	if err != nil && strings.Contains(err.Error(), "org_teams_ws_slug_active_uq") {
		return Team{}, ErrDuplicateSlug
	}
	return saved, err
}

func (s *PostgresStore) UpdateTeam(ctx context.Context, workspaceID, teamID, name, description, visibility string) (Team, error) {
	if strings.TrimSpace(visibility) != "" && !ValidTeamVisibility(visibility) {
		return Team{}, fmt.Errorf("%w: invalid visibility", ErrInvalidInput)
	}
	var saved Team
	err := s.pool.QueryRow(ctx, `
		UPDATE org_teams
		SET name = CASE WHEN $3 <> '' THEN $3 ELSE name END,
		    description = CASE WHEN $4 <> '' THEN $4 ELSE description END,
		    default_resource_visibility = CASE WHEN $5 <> '' THEN $5 ELSE default_resource_visibility END,
		    updated_at = NOW()
		WHERE workspace_id = $1 AND id = $2
		RETURNING id, workspace_id, slug, name, description, dept_id, default_resource_visibility, created_by, archived_at, created_at, updated_at
	`, workspaceID, teamID, strings.TrimSpace(name), strings.TrimSpace(description), strings.TrimSpace(visibility)).Scan(
		&saved.ID, &saved.WorkspaceID, &saved.Slug, &saved.Name, &saved.Description, &saved.DeptID, &saved.DefaultResourceVisibility, &saved.CreatedBy, &saved.ArchivedAt, &saved.CreatedAt, &saved.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Team{}, ErrNotFound
	}
	return saved, err
}

func (s *PostgresStore) ArchiveTeam(ctx context.Context, workspaceID, teamID string) error {
	now := time.Now().UTC()
	tag, err := s.pool.Exec(ctx, `
		UPDATE org_teams SET archived_at = $3, updated_at = $3
		WHERE workspace_id = $1 AND id = $2 AND archived_at IS NULL
	`, workspaceID, teamID, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresStore) ListTeamMembers(ctx context.Context, workspaceID, teamID string) ([]TeamMember, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, workspace_id, team_id, principal_kind, principal_id, role, added_by, created_at
		FROM org_team_members
		WHERE workspace_id = $1 AND team_id = $2
		ORDER BY principal_id ASC
	`, workspaceID, teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]TeamMember, 0)
	for rows.Next() {
		var tm TeamMember
		if err := rows.Scan(&tm.ID, &tm.WorkspaceID, &tm.TeamID, &tm.PrincipalKind, &tm.PrincipalID, &tm.Role, &tm.AddedBy, &tm.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, tm)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertTeamMember(ctx context.Context, tm TeamMember) (TeamMember, error) {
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
	if tm.ID == "" {
		tm.ID = newID("tm")
	}
	var saved TeamMember
	err := s.pool.QueryRow(ctx, `
		INSERT INTO org_team_members (id, workspace_id, team_id, principal_kind, principal_id, role, added_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (team_id, principal_kind, principal_id)
		DO UPDATE SET role = EXCLUDED.role
		RETURNING id, workspace_id, team_id, principal_kind, principal_id, role, added_by, created_at
	`, tm.ID, tm.WorkspaceID, tm.TeamID, tm.PrincipalKind, tm.PrincipalID, tm.Role, tm.AddedBy).Scan(
		&saved.ID, &saved.WorkspaceID, &saved.TeamID, &saved.PrincipalKind, &saved.PrincipalID, &saved.Role, &saved.AddedBy, &saved.CreatedAt,
	)
	return saved, err
}

func (s *PostgresStore) RemoveTeamMember(ctx context.Context, workspaceID, teamID, principalID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM org_team_members WHERE workspace_id = $1 AND team_id = $2 AND principal_id = $3
	`, workspaceID, teamID, principalID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}
