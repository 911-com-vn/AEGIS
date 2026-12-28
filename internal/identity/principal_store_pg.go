package identity

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/pgpoolcfg"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// PostgresPrincipalStore persists managed principals in db/migrations/0031_principals_registry.sql.
type PostgresPrincipalStore struct {
	db     *sql.DB
	ownsDB bool
}

// NewPostgresPrincipalStoreWithDB wraps an externally managed *sql.DB without taking ownership.
func NewPostgresPrincipalStoreWithDB(db *sql.DB) *PostgresPrincipalStore {
	return &PostgresPrincipalStore{db: db, ownsDB: false}
}

func NewPostgresPrincipalStore(ctx context.Context, dsn string) (*PostgresPrincipalStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("identity/pg: open: %w", err)
	}
	pgpoolcfg.ConfigureSQLDB(db, int(pgpoolcfg.DefaultStoreMaxConns))
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("identity/pg: ping: %w", err)
	}
	return &PostgresPrincipalStore{db: db, ownsDB: true}, nil
}

func (s *PostgresPrincipalStore) Close() error {
	if !s.ownsDB || s.db == nil {
		return nil
	}
	return s.db.Close()
}

const principalColumns = `principal_id, kind, display_name, email, dept_id,
	workspaces, flags, roles, tags, suspended, suspended_reason, suspended_by, suspended_at,
	created_at, updated_at`

func (s *PostgresPrincipalStore) List(ctx context.Context) ([]PrincipalRecord, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+principalColumns+` FROM principals ORDER BY principal_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("identity/pg: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]PrincipalRecord, 0, 16)
	for rows.Next() {
		r, err := scanPrincipal(rows)
		if err != nil {
			return nil, fmt.Errorf("identity/pg: scan: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresPrincipalStore) Get(ctx context.Context, id string) (PrincipalRecord, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+principalColumns+` FROM principals WHERE principal_id = $1`, id)
	r, err := scanPrincipal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PrincipalRecord{}, ErrPrincipalNotFound
	}
	if err != nil {
		return PrincipalRecord{}, fmt.Errorf("identity/pg: get %s: %w", id, err)
	}
	return r, nil
}

func (s *PostgresPrincipalStore) Upsert(ctx context.Context, rec PrincipalRecord) (PrincipalRecord, error) {
	if rec.Kind == "" {
		if strings.HasPrefix(rec.ID, "agt_") {
			rec.Kind = "agent"
		} else {
			rec.Kind = "human"
		}
	}
	wsJSON, err := json.Marshal(nonNilStrings(rec.Workspaces))
	if err != nil {
		return PrincipalRecord{}, fmt.Errorf("identity/pg: marshal workspaces: %w", err)
	}
	flJSON, err := json.Marshal(nonNilStrings(rec.Flags))
	if err != nil {
		return PrincipalRecord{}, fmt.Errorf("identity/pg: marshal flags: %w", err)
	}
	rolesJSON, err := json.Marshal(nonNilStrings(rec.Roles))
	if err != nil {
		return PrincipalRecord{}, fmt.Errorf("identity/pg: marshal roles: %w", err)
	}
	tagsJSON, err := json.Marshal(nonNilStrings(rec.Tags))
	if err != nil {
		return PrincipalRecord{}, fmt.Errorf("identity/pg: marshal tags: %w", err)
	}
	row := s.db.QueryRowContext(ctx, `
		INSERT INTO principals (
			principal_id, kind, display_name, email, dept_id,
			workspaces, flags, roles, tags, suspended, suspended_reason, suspended_by, suspended_at,
			created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, NOW(), NOW())
		ON CONFLICT (principal_id) DO UPDATE SET
			kind = EXCLUDED.kind,
			display_name = CASE WHEN EXCLUDED.display_name <> '' THEN EXCLUDED.display_name ELSE principals.display_name END,
			email = CASE WHEN EXCLUDED.email <> '' THEN EXCLUDED.email ELSE principals.email END,
			dept_id = CASE WHEN EXCLUDED.dept_id <> '' THEN EXCLUDED.dept_id ELSE principals.dept_id END,
			workspaces = CASE WHEN jsonb_array_length(EXCLUDED.workspaces) > 0 THEN EXCLUDED.workspaces ELSE principals.workspaces END,
			flags = CASE WHEN jsonb_array_length(EXCLUDED.flags) > 0 THEN EXCLUDED.flags ELSE principals.flags END,
			roles = CASE WHEN jsonb_array_length(EXCLUDED.roles) > 0 THEN EXCLUDED.roles ELSE principals.roles END,
			tags = CASE WHEN jsonb_array_length(EXCLUDED.tags) > 0 THEN EXCLUDED.tags ELSE principals.tags END,
			updated_at = NOW()
		RETURNING `+principalColumns,
		rec.ID, rec.Kind, rec.DisplayName, rec.Email, rec.DeptID,
		wsJSON, flJSON, rolesJSON, tagsJSON, rec.Suspended, rec.SuspendedReason, rec.SuspendedBy, rec.SuspendedAt)
	return scanPrincipal(row)
}

func (s *PostgresPrincipalStore) SetSuspended(ctx context.Context, id string, suspended bool, reason, actorID string) (PrincipalRecord, error) {
	kind := "agent"
	if strings.HasPrefix(id, "usr_") {
		kind = "human"
	}
	var suspAt any
	if suspended {
		now := time.Now().UTC()
		suspAt = now
	}
	if !suspended {
		reason = ""
	}
	row := s.db.QueryRowContext(ctx, `
		INSERT INTO principals (
			principal_id, kind, display_name, suspended, suspended_reason, suspended_by, suspended_at,
			created_at, updated_at
		) VALUES ($1, $2, $1, $3, $4, $5, $6, NOW(), NOW())
		ON CONFLICT (principal_id) DO UPDATE SET
			suspended = EXCLUDED.suspended,
			suspended_reason = EXCLUDED.suspended_reason,
			suspended_by = EXCLUDED.suspended_by,
			suspended_at = EXCLUDED.suspended_at,
			updated_at = NOW()
		RETURNING `+principalColumns,
		id, kind, suspended, strings.TrimSpace(reason), actorID, suspAt)
	return scanPrincipal(row)
}

func (s *PostgresPrincipalStore) GrantFlag(ctx context.Context, id, flag string) (PrincipalRecord, error) {
	flag = strings.TrimSpace(flag)
	kind := "agent"
	if strings.HasPrefix(id, "usr_") {
		kind = "human"
	}
	flBytes, _ := json.Marshal([]string{flag})
	row := s.db.QueryRowContext(ctx, `
		INSERT INTO principals (principal_id, kind, display_name, flags, created_at, updated_at)
		VALUES ($1, $2, $1, $3::jsonb, NOW(), NOW())
		ON CONFLICT (principal_id) DO UPDATE SET
			flags = CASE
				WHEN principals.flags @> $3::jsonb THEN principals.flags
				ELSE principals.flags || $3::jsonb
			END,
			updated_at = NOW()
		RETURNING `+principalColumns,
		id, kind, string(flBytes))
	return scanPrincipal(row)
}

func (s *PostgresPrincipalStore) RevokeFlag(ctx context.Context, id, flag string) (PrincipalRecord, error) {
	row := s.db.QueryRowContext(ctx, `
		UPDATE principals
		   SET flags = COALESCE(
		           (SELECT jsonb_agg(elem) FROM jsonb_array_elements_text(flags) AS elem WHERE elem <> $2),
		           '[]'::jsonb
		       ),
		       updated_at = NOW()
		 WHERE principal_id = $1
		RETURNING `+principalColumns,
		id, flag)
	r, err := scanPrincipal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PrincipalRecord{}, ErrPrincipalNotFound
	}
	return r, err
}

func (s *PostgresPrincipalStore) SetRolesTags(ctx context.Context, id string, roles, tags []string) (PrincipalRecord, error) {
	cleanRoles, err := SanitizeRolesOrTags(roles)
	if err != nil {
		return PrincipalRecord{}, err
	}
	cleanTags, err := SanitizeRolesOrTags(tags)
	if err != nil {
		return PrincipalRecord{}, err
	}
	rolesJSON, err := json.Marshal(cleanRoles)
	if err != nil {
		return PrincipalRecord{}, fmt.Errorf("identity/pg: marshal roles: %w", err)
	}
	tagsJSON, err := json.Marshal(cleanTags)
	if err != nil {
		return PrincipalRecord{}, fmt.Errorf("identity/pg: marshal tags: %w", err)
	}
	row := s.db.QueryRowContext(ctx, `
		UPDATE principals
		   SET roles = $2::jsonb,
		       tags  = $3::jsonb,
		       updated_at = NOW()
		 WHERE principal_id = $1
		RETURNING `+principalColumns,
		id, string(rolesJSON), string(tagsJSON))
	r, err := scanPrincipal(row)
	if errors.Is(err, sql.ErrNoRows) {
		return PrincipalRecord{}, ErrPrincipalNotFound
	}
	return r, err
}

func (s *PostgresPrincipalStore) ListSuspendedIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT principal_id FROM principals WHERE suspended = TRUE ORDER BY principal_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("identity/pg: list suspended: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

type scanPrincipalRow interface {
	Scan(dest ...any) error
}

func scanPrincipal(r scanPrincipalRow) (PrincipalRecord, error) {
	var (
		rec        PrincipalRecord
		wsBytes    []byte
		flBytes    []byte
		rolesBytes []byte
		tagsBytes  []byte
		suspAt     sql.NullTime
	)
	err := r.Scan(
		&rec.ID, &rec.Kind, &rec.DisplayName, &rec.Email, &rec.DeptID,
		&wsBytes, &flBytes, &rolesBytes, &tagsBytes, &rec.Suspended, &rec.SuspendedReason, &rec.SuspendedBy, &suspAt,
		&rec.CreatedAt, &rec.UpdatedAt,
	)
	if err != nil {
		return PrincipalRecord{}, err
	}
	if suspAt.Valid {
		t := suspAt.Time
		rec.SuspendedAt = &t
	}
	if len(wsBytes) > 0 {
		_ = json.Unmarshal(wsBytes, &rec.Workspaces)
	}
	if len(flBytes) > 0 {
		_ = json.Unmarshal(flBytes, &rec.Flags)
	}
	if len(rolesBytes) > 0 {
		_ = json.Unmarshal(rolesBytes, &rec.Roles)
	}
	if len(tagsBytes) > 0 {
		_ = json.Unmarshal(tagsBytes, &rec.Tags)
	}
	return clonePrincipal(rec), nil
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}
