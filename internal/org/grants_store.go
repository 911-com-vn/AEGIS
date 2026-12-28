package org

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/authz"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PermissionGrant represents one row of principal_permission_grants (0054).
type PermissionGrant struct {
	ID            string         `json:"id"`
	WorkspaceID   string         `json:"workspace_id"`
	PrincipalKind string         `json:"principal_kind"`
	PrincipalID   string         `json:"principal_id"`
	PermissionKey string         `json:"permission_key"`
	Scope         map[string]any `json:"scope"`
	GrantedBy     string         `json:"granted_by,omitempty"`
	CreatedAt     time.Time      `json:"created_at"`
	UpdatedAt     time.Time      `json:"updated_at"`
}

// InteractionPolicy represents one row of agent_interaction_policies (0054).
type InteractionPolicy struct {
	WorkspaceID string          `json:"workspace_id"`
	AgentID     string          `json:"agent_id"`
	Overrides   map[string]bool `json:"overrides"`
	Effective   map[string]bool `json:"effective"`
	UpdatedBy   string          `json:"updated_by,omitempty"`
	UpdatedAt   time.Time       `json:"updated_at"`
}

// GrantsStore persists fine-grained permission grants and agent interaction policies.
type GrantsStore interface {
	ListGrants(ctx context.Context, workspaceID, principalID string) ([]PermissionGrant, error)
	UpsertGrant(ctx context.Context, g PermissionGrant) (PermissionGrant, error)
	RevokeGrant(ctx context.Context, workspaceID, principalID, permissionKey string) error

	GetInteractionPolicy(ctx context.Context, workspaceID, agentID string) (InteractionPolicy, error)
	PatchInteractionPolicy(ctx context.Context, workspaceID, agentID string, patch map[string]*bool, actorID string) (InteractionPolicy, error)
}

// MemoryGrantsStore is the standalone/in-memory fallback.
type MemoryGrantsStore struct {
	mu       sync.RWMutex
	grants   map[string]PermissionGrant   // ws|pid|key -> grant
	policies map[string]InteractionPolicy // ws|agentId -> policy
}

func NewMemoryGrantsStore() *MemoryGrantsStore {
	return &MemoryGrantsStore{
		grants:   map[string]PermissionGrant{},
		policies: map[string]InteractionPolicy{},
	}
}

func (s *MemoryGrantsStore) ListGrants(_ context.Context, workspaceID, principalID string) ([]PermissionGrant, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]PermissionGrant, 0)
	for _, g := range s.grants {
		if g.WorkspaceID == workspaceID && g.PrincipalID == principalID {
			out = append(out, g)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].PermissionKey < out[j].PermissionKey })
	return out, nil
}

func (s *MemoryGrantsStore) UpsertGrant(_ context.Context, g PermissionGrant) (PermissionGrant, error) {
	g.WorkspaceID = strings.TrimSpace(g.WorkspaceID)
	g.PrincipalID = strings.TrimSpace(g.PrincipalID)
	g.PermissionKey = strings.TrimSpace(g.PermissionKey)
	if g.PrincipalKind == "" {
		if strings.HasPrefix(g.PrincipalID, "agt_") {
			g.PrincipalKind = "agent"
		} else {
			g.PrincipalKind = "human"
		}
	}
	if g.Scope == nil {
		g.Scope = map[string]any{}
	}
	if g.WorkspaceID == "" || g.PrincipalID == "" || !authz.IsKnownPermissionKey(g.PermissionKey) {
		return PermissionGrant{}, fmt.Errorf("%w: invalid permission grant", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := g.WorkspaceID + "|" + g.PrincipalID + "|" + g.PermissionKey
	now := time.Now().UTC()
	if existing, ok := s.grants[key]; ok {
		existing.Scope = g.Scope
		existing.GrantedBy = g.GrantedBy
		existing.UpdatedAt = now
		s.grants[key] = existing
		return existing, nil
	}
	if g.ID == "" {
		g.ID = newID("grant")
	}
	g.CreatedAt = now
	g.UpdatedAt = now
	s.grants[key] = g
	return g, nil
}

func (s *MemoryGrantsStore) RevokeGrant(_ context.Context, workspaceID, principalID, permissionKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := workspaceID + "|" + principalID + "|" + permissionKey
	if _, ok := s.grants[key]; !ok {
		return ErrNotFound
	}
	delete(s.grants, key)
	return nil
}

func (s *MemoryGrantsStore) GetInteractionPolicy(_ context.Context, workspaceID, agentID string) (InteractionPolicy, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := workspaceID + "|" + agentID
	if p, ok := s.policies[key]; ok {
		p.Effective = authz.EffectiveInteractionPermissions(p.Overrides)
		return p, nil
	}
	return InteractionPolicy{
		WorkspaceID: workspaceID,
		AgentID:     agentID,
		Overrides:   map[string]bool{},
		Effective:   authz.EffectiveInteractionPermissions(nil),
	}, nil
}

func (s *MemoryGrantsStore) PatchInteractionPolicy(_ context.Context, workspaceID, agentID string, patch map[string]*bool, actorID string) (InteractionPolicy, error) {
	if len(patch) == 0 {
		return InteractionPolicy{}, fmt.Errorf("%w: empty patch", ErrInvalidInput)
	}
	checkMap := make(map[string]bool, len(patch))
	for k := range patch {
		checkMap[k] = true
	}
	if err := authz.ValidateInteractionOverrides(checkMap); err != nil {
		return InteractionPolicy{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	key := workspaceID + "|" + agentID
	cur := map[string]bool{}
	if existing, ok := s.policies[key]; ok {
		for k, v := range existing.Overrides {
			cur[k] = v
		}
	}
	for k, v := range patch {
		if v == nil {
			delete(cur, k)
		} else {
			cur[k] = *v
		}
	}
	saved := InteractionPolicy{
		WorkspaceID: workspaceID,
		AgentID:     agentID,
		Overrides:   cur,
		Effective:   authz.EffectiveInteractionPermissions(cur),
		UpdatedBy:   actorID,
		UpdatedAt:   time.Now().UTC(),
	}
	s.policies[key] = saved
	return saved, nil
}

// PostgresGrantsStore implements GrantsStore against Postgres migration 0054.
type PostgresGrantsStore struct {
	pool *pgxpool.Pool
}

func NewPostgresGrantsStore(pool *pgxpool.Pool) *PostgresGrantsStore {
	return &PostgresGrantsStore{pool: pool}
}

func (s *PostgresGrantsStore) ListGrants(ctx context.Context, workspaceID, principalID string) ([]PermissionGrant, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, workspace_id, principal_kind, principal_id, permission_key, scope, granted_by, created_at, updated_at
		FROM principal_permission_grants
		WHERE workspace_id = $1 AND principal_id = $2
		ORDER BY permission_key ASC
	`, workspaceID, principalID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]PermissionGrant, 0)
	for rows.Next() {
		var g PermissionGrant
		var rawScope []byte
		if err := rows.Scan(&g.ID, &g.WorkspaceID, &g.PrincipalKind, &g.PrincipalID, &g.PermissionKey, &rawScope, &g.GrantedBy, &g.CreatedAt, &g.UpdatedAt); err != nil {
			return nil, err
		}
		g.Scope = map[string]any{}
		if len(rawScope) > 0 {
			_ = json.Unmarshal(rawScope, &g.Scope)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *PostgresGrantsStore) UpsertGrant(ctx context.Context, g PermissionGrant) (PermissionGrant, error) {
	g.WorkspaceID = strings.TrimSpace(g.WorkspaceID)
	g.PrincipalID = strings.TrimSpace(g.PrincipalID)
	g.PermissionKey = strings.TrimSpace(g.PermissionKey)
	if g.PrincipalKind == "" {
		if strings.HasPrefix(g.PrincipalID, "agt_") {
			g.PrincipalKind = "agent"
		} else {
			g.PrincipalKind = "human"
		}
	}
	if g.Scope == nil {
		g.Scope = map[string]any{}
	}
	if g.WorkspaceID == "" || g.PrincipalID == "" || !authz.IsKnownPermissionKey(g.PermissionKey) {
		return PermissionGrant{}, fmt.Errorf("%w: invalid permission grant", ErrInvalidInput)
	}
	if g.ID == "" {
		g.ID = newID("grant")
	}
	scopeBytes, _ := json.Marshal(g.Scope)
	var saved PermissionGrant
	var rawScope []byte
	err := s.pool.QueryRow(ctx, `
		INSERT INTO principal_permission_grants (id, workspace_id, principal_kind, principal_id, permission_key, scope, granted_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (workspace_id, principal_kind, principal_id, permission_key)
		DO UPDATE SET scope = EXCLUDED.scope, granted_by = EXCLUDED.granted_by, updated_at = NOW()
		RETURNING id, workspace_id, principal_kind, principal_id, permission_key, scope, granted_by, created_at, updated_at
	`, g.ID, g.WorkspaceID, g.PrincipalKind, g.PrincipalID, g.PermissionKey, scopeBytes, g.GrantedBy).Scan(
		&saved.ID, &saved.WorkspaceID, &saved.PrincipalKind, &saved.PrincipalID, &saved.PermissionKey, &rawScope, &saved.GrantedBy, &saved.CreatedAt, &saved.UpdatedAt,
	)
	if err != nil {
		return PermissionGrant{}, err
	}
	saved.Scope = map[string]any{}
	if len(rawScope) > 0 {
		_ = json.Unmarshal(rawScope, &saved.Scope)
	}
	return saved, nil
}

func (s *PostgresGrantsStore) RevokeGrant(ctx context.Context, workspaceID, principalID, permissionKey string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM principal_permission_grants
		WHERE workspace_id = $1 AND principal_id = $2 AND permission_key = $3
	`, workspaceID, principalID, permissionKey)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresGrantsStore) GetInteractionPolicy(ctx context.Context, workspaceID, agentID string) (InteractionPolicy, error) {
	var raw []byte
	var updatedBy string
	var updatedAt time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT overrides, updated_by, updated_at
		FROM agent_interaction_policies
		WHERE workspace_id = $1 AND agent_id = $2
	`, workspaceID, agentID).Scan(&raw, &updatedBy, &updatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return InteractionPolicy{
			WorkspaceID: workspaceID,
			AgentID:     agentID,
			Overrides:   map[string]bool{},
			Effective:   authz.EffectiveInteractionPermissions(nil),
		}, nil
	}
	if err != nil {
		return InteractionPolicy{}, err
	}
	overrides := map[string]bool{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &overrides)
	}
	return InteractionPolicy{
		WorkspaceID: workspaceID,
		AgentID:     agentID,
		Overrides:   overrides,
		Effective:   authz.EffectiveInteractionPermissions(overrides),
		UpdatedBy:   updatedBy,
		UpdatedAt:   updatedAt,
	}, nil
}

func (s *PostgresGrantsStore) PatchInteractionPolicy(ctx context.Context, workspaceID, agentID string, patch map[string]*bool, actorID string) (InteractionPolicy, error) {
	if len(patch) == 0 {
		return InteractionPolicy{}, fmt.Errorf("%w: empty patch", ErrInvalidInput)
	}
	checkMap := make(map[string]bool, len(patch))
	for k := range patch {
		checkMap[k] = true
	}
	if err := authz.ValidateInteractionOverrides(checkMap); err != nil {
		return InteractionPolicy{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	existing, err := s.GetInteractionPolicy(ctx, workspaceID, agentID)
	if err != nil {
		return InteractionPolicy{}, err
	}
	cur := existing.Overrides
	if cur == nil {
		cur = map[string]bool{}
	}
	for k, v := range patch {
		if v == nil {
			delete(cur, k)
		} else {
			cur[k] = *v
		}
	}
	raw, _ := json.Marshal(cur)
	var updatedAt time.Time
	err = s.pool.QueryRow(ctx, `
		INSERT INTO agent_interaction_policies (workspace_id, agent_id, overrides, updated_by)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (workspace_id, agent_id)
		DO UPDATE SET overrides = EXCLUDED.overrides, updated_by = EXCLUDED.updated_by, updated_at = NOW()
		RETURNING updated_at
	`, workspaceID, agentID, raw, actorID).Scan(&updatedAt)
	if err != nil {
		return InteractionPolicy{}, err
	}
	return InteractionPolicy{
		WorkspaceID: workspaceID,
		AgentID:     agentID,
		Overrides:   cur,
		Effective:   authz.EffectiveInteractionPermissions(cur),
		UpdatedBy:   actorID,
		UpdatedAt:   updatedAt,
	}, nil
}
