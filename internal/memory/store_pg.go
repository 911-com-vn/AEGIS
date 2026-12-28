package memory

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresStore persists memory_entries & memory_bindings against migrations 0056 & 0058.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

func escapeLike(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	s = strings.ReplaceAll(s, `%`, `\%`)
	s = strings.ReplaceAll(s, `_`, `\_`)
	return s
}

func scanMemoryEntry(row pgx.Row) (MemoryEntry, error) {
	var e MemoryEntry
	var rawProv []byte
	err := row.Scan(&e.ID, &e.WorkspaceID, &e.ScopeKind, &e.ScopeID, &e.TeamID, &e.Kind, &e.Title, &e.Content,
		&e.Locked, &e.UserSaved, &e.Archived, &rawProv, &e.UseCount, &e.LastUsedAt, &e.CreatedBy, &e.CreatedAt, &e.UpdatedAt)
	if err != nil {
		return MemoryEntry{}, err
	}
	if len(rawProv) > 0 {
		_ = json.Unmarshal(rawProv, &e.Provenance)
	}
	return e, nil
}

func (s *PostgresStore) ListEntries(ctx context.Context, f ListFilter) ([]MemoryEntry, error) {
	conds := []string{"workspace_id = $1"}
	args := []any{f.WorkspaceID}
	if !f.IncludeArchived {
		conds = append(conds, "archived = FALSE")
	}
	if strings.TrimSpace(f.ScopeKind) != "" {
		args = append(args, strings.TrimSpace(f.ScopeKind))
		conds = append(conds, fmt.Sprintf("scope_kind = $%d", len(args)))
	}
	if strings.TrimSpace(f.ScopeID) != "" {
		args = append(args, strings.TrimSpace(f.ScopeID))
		conds = append(conds, fmt.Sprintf("scope_id = $%d", len(args)))
	}
	if q := strings.TrimSpace(f.Query); q != "" {
		args = append(args, "%"+escapeLike(strings.ToLower(q))+"%")
		conds = append(conds, fmt.Sprintf(`(LOWER(title) LIKE $%d ESCAPE '\' OR LOWER(content) LIKE $%d ESCAPE '\')`, len(args), len(args)))
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	args = append(args, limit)
	sqlQ := fmt.Sprintf(`
		SELECT id, workspace_id, scope_kind, scope_id, team_id, kind, title, content,
		       locked, user_saved, archived, provenance, use_count, last_used_at, created_by, created_at, updated_at
		FROM memory_entries
		WHERE %s
		ORDER BY locked DESC, user_saved DESC, last_used_at DESC
		LIMIT $%d
	`, strings.Join(conds, " AND "), len(args))

	rows, err := s.pool.Query(ctx, sqlQ, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MemoryEntry, 0)
	for rows.Next() {
		e, err := scanMemoryEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListForHydration(ctx context.Context, workspaceID, factoryID, agentID string) ([]MemoryEntry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, workspace_id, scope_kind, scope_id, team_id, kind, title, content,
		       locked, user_saved, archived, provenance, use_count, last_used_at, created_by, created_at, updated_at
		FROM memory_entries
		WHERE workspace_id = $1 AND archived = FALSE AND (
			(scope_kind = 'workspace' AND scope_id = $1)
			OR ($2 <> '' AND scope_kind = 'factory' AND scope_id = $2)
			OR ($3 <> '' AND scope_kind = 'agent' AND scope_id = $3)
		)
		ORDER BY locked DESC, user_saved DESC, last_used_at DESC
		LIMIT 500
	`, workspaceID, strings.TrimSpace(factoryID), strings.TrimSpace(agentID))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MemoryEntry, 0)
	for rows.Next() {
		e, err := scanMemoryEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *PostgresStore) ListEvictionCandidates(ctx context.Context, workspaceID, scopeKind, scopeID string) ([]MemoryEntry, error) {
	conds := []string{"workspace_id = $1", "archived = FALSE"}
	args := []any{workspaceID}
	if strings.TrimSpace(scopeKind) != "" {
		args = append(args, strings.TrimSpace(scopeKind))
		conds = append(conds, fmt.Sprintf("scope_kind = $%d", len(args)))
	}
	if strings.TrimSpace(scopeID) != "" {
		args = append(args, strings.TrimSpace(scopeID))
		conds = append(conds, fmt.Sprintf("scope_id = $%d", len(args)))
	}
	sqlQ := fmt.Sprintf(`
		SELECT id, workspace_id, scope_kind, scope_id, team_id, kind, title, content,
		       locked, user_saved, archived, provenance, use_count, last_used_at, created_by, created_at, updated_at
		FROM memory_entries
		WHERE %s
		ORDER BY last_used_at ASC
	`, strings.Join(conds, " AND "))

	rows, err := s.pool.Query(ctx, sqlQ, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MemoryEntry, 0)
	for rows.Next() {
		e, err := scanMemoryEntry(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetEntry(ctx context.Context, workspaceID, id string) (MemoryEntry, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT id, workspace_id, scope_kind, scope_id, team_id, kind, title, content,
		       locked, user_saved, archived, provenance, use_count, last_used_at, created_by, created_at, updated_at
		FROM memory_entries
		WHERE workspace_id = $1 AND id = $2
	`, workspaceID, id)
	e, err := scanMemoryEntry(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return MemoryEntry{}, ErrNotFound
	}
	return e, err
}

func (s *PostgresStore) CreateEntry(ctx context.Context, e MemoryEntry) (MemoryEntry, error) {
	e.WorkspaceID = strings.TrimSpace(e.WorkspaceID)
	e.ScopeKind = strings.TrimSpace(e.ScopeKind)
	e.ScopeID = strings.TrimSpace(e.ScopeID)
	e.Title = strings.TrimSpace(e.Title)
	e.Content = strings.TrimSpace(e.Content)
	if e.Kind == "" {
		e.Kind = KindFact
	}
	if e.ScopeKind == "" {
		e.ScopeKind = ScopeWorkspace
	}
	if e.ScopeID == "" {
		e.ScopeID = e.WorkspaceID
	}
	if e.WorkspaceID == "" || e.Content == "" || !ValidScopeKind(e.ScopeKind) || !ValidEntryKind(e.Kind) {
		return MemoryEntry{}, fmt.Errorf("%w: invalid memory entry", ErrInvalidInput)
	}
	// P0-1: Always generate ID server-side.
	e.ID = newID("mem")
	if e.LastUsedAt.IsZero() {
		e.LastUsedAt = time.Now().UTC()
	}
	provBytes, _ := json.Marshal(e.Provenance)
	row := s.pool.QueryRow(ctx, `
		INSERT INTO memory_entries (id, workspace_id, scope_kind, scope_id, team_id, kind, title, content, locked, user_saved, archived, provenance, last_used_at, created_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING id, workspace_id, scope_kind, scope_id, team_id, kind, title, content, locked, user_saved, archived, provenance, use_count, last_used_at, created_by, created_at, updated_at
	`, e.ID, e.WorkspaceID, e.ScopeKind, e.ScopeID, e.TeamID, e.Kind, e.Title, e.Content,
		e.Locked, e.UserSaved, e.Archived, provBytes, e.LastUsedAt, e.CreatedBy)
	return scanMemoryEntry(row)
}

func (s *PostgresStore) PatchEntry(ctx context.Context, workspaceID, id string, patch PatchEntryInput, actorIsHuman bool) (MemoryEntry, error) {
	norm, err := normalizePatch(patch)
	if err != nil {
		return MemoryEntry{}, err
	}
	if !actorIsHuman {
		existing, err := s.GetEntry(ctx, workspaceID, id)
		if err != nil {
			return MemoryEntry{}, err
		}
		if existing.Locked {
			return MemoryEntry{}, ErrLockedImmutable
		}
	}
	row := s.pool.QueryRow(ctx, `
		UPDATE memory_entries
		SET title = COALESCE($3, title),
		    content = COALESCE($4, content),
		    locked = COALESCE($5, locked),
		    archived = COALESCE($6, archived),
		    updated_at = NOW()
		WHERE workspace_id = $1 AND id = $2 AND ($7 OR locked = FALSE)
		RETURNING id, workspace_id, scope_kind, scope_id, team_id, kind, title, content, locked, user_saved, archived, provenance, use_count, last_used_at, created_by, created_at, updated_at
	`, workspaceID, id, norm.Title, norm.Content, norm.Locked, norm.Archived, actorIsHuman)
	saved, err := scanMemoryEntry(row)
	if errors.Is(err, pgx.ErrNoRows) {
		if !actorIsHuman {
			if existing, gerr := s.GetEntry(ctx, workspaceID, id); gerr == nil && existing.Locked {
				return MemoryEntry{}, ErrLockedImmutable
			}
		}
		return MemoryEntry{}, ErrNotFound
	}
	return saved, err
}

func (s *PostgresStore) TouchEntries(ctx context.Context, workspaceID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE memory_entries SET use_count = use_count + 1, last_used_at = NOW()
		WHERE workspace_id = $1 AND id = ANY($2)
	`, workspaceID, ids)
	return err
}

func (s *PostgresStore) ArchiveEntries(ctx context.Context, workspaceID string, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE memory_entries SET archived = TRUE, updated_at = NOW()
		WHERE workspace_id = $1 AND id = ANY($2) AND locked = FALSE AND user_saved = FALSE
	`, workspaceID, ids)
	return err
}

func (s *PostgresStore) ListBindings(ctx context.Context, workspaceID string) ([]MemoryBinding, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, workspace_id, target_kind, target_id, provider_key, config, auto_hydrate, auto_capture, updated_by, updated_at
		FROM memory_bindings
		WHERE workspace_id = $1
		ORDER BY target_kind ASC, target_id ASC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]MemoryBinding, 0)
	for rows.Next() {
		var b MemoryBinding
		var rawCfg []byte
		if err := rows.Scan(&b.ID, &b.WorkspaceID, &b.TargetKind, &b.TargetID, &b.ProviderKey, &rawCfg, &b.AutoHydrate, &b.AutoCapture, &b.UpdatedBy, &b.UpdatedAt); err != nil {
			return nil, err
		}
		b.Config = map[string]any{}
		if len(rawCfg) > 0 {
			_ = json.Unmarshal(rawCfg, &b.Config)
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertBinding(ctx context.Context, b MemoryBinding) (MemoryBinding, error) {
	b.WorkspaceID = strings.TrimSpace(b.WorkspaceID)
	b.TargetKind = strings.TrimSpace(b.TargetKind)
	b.TargetID = strings.TrimSpace(b.TargetID)
	b.ProviderKey = strings.TrimSpace(b.ProviderKey)
	if b.TargetKind == "" {
		b.TargetKind = ScopeWorkspace
	}
	if b.TargetID == "" {
		b.TargetID = b.WorkspaceID
	}
	if b.ProviderKey == "" {
		b.ProviderKey = ProviderPostgresBuiltin
	}
	b.Config = cloneAnyMap(b.Config)
	if b.WorkspaceID == "" || !ValidScopeKind(b.TargetKind) || !ValidProviderKey(b.ProviderKey) {
		return MemoryBinding{}, fmt.Errorf("%w: invalid memory binding", ErrInvalidInput)
	}
	b.ID = newID("mbind")
	cfgBytes, _ := json.Marshal(b.Config)
	var saved MemoryBinding
	var rawCfg []byte
	err := s.pool.QueryRow(ctx, `
		INSERT INTO memory_bindings (id, workspace_id, target_kind, target_id, provider_key, config, auto_hydrate, auto_capture, updated_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		ON CONFLICT (workspace_id, target_kind, target_id)
		DO UPDATE SET provider_key = EXCLUDED.provider_key, config = EXCLUDED.config,
		              auto_hydrate = EXCLUDED.auto_hydrate, auto_capture = EXCLUDED.auto_capture,
		              updated_by = EXCLUDED.updated_by, updated_at = NOW()
		RETURNING id, workspace_id, target_kind, target_id, provider_key, config, auto_hydrate, auto_capture, updated_by, updated_at
	`, b.ID, b.WorkspaceID, b.TargetKind, b.TargetID, b.ProviderKey, cfgBytes, b.AutoHydrate, b.AutoCapture, b.UpdatedBy).Scan(
		&saved.ID, &saved.WorkspaceID, &saved.TargetKind, &saved.TargetID, &saved.ProviderKey, &rawCfg, &saved.AutoHydrate, &saved.AutoCapture, &saved.UpdatedBy, &saved.UpdatedAt,
	)
	if err != nil {
		return MemoryBinding{}, err
	}
	saved.Config = map[string]any{}
	if len(rawCfg) > 0 {
		_ = json.Unmarshal(rawCfg, &saved.Config)
	}
	return saved, nil
}
