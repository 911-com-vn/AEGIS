package workspace

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/aegis/aegis/internal/pgpoolcfg"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// PostgresStore persists managed workspaces in db/migrations/0032_workspaces_registry.sql.
type PostgresStore struct {
	db     *sql.DB
	ownsDB bool
}

// NewPostgresStoreWithDB wraps an externally managed *sql.DB without taking ownership.
func NewPostgresStoreWithDB(db *sql.DB) *PostgresStore {
	return &PostgresStore{db: db, ownsDB: false}
}

func NewPostgresStore(ctx context.Context, dsn string) (*PostgresStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("workspace/pg: open: %w", err)
	}
	pgpoolcfg.ConfigureSQLDB(db, int(pgpoolcfg.DefaultStoreMaxConns))
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("workspace/pg: ping: %w", err)
	}
	return &PostgresStore{db: db, ownsDB: true}, nil
}

func (s *PostgresStore) Close() error {
	if !s.ownsDB || s.db == nil {
		return nil
	}
	return s.db.Close()
}

const workspaceColumns = `workspace_id, display_name, datasource_id, llm_mode, description, archived, created_at, updated_at`

func (s *PostgresStore) List(ctx context.Context) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces ORDER BY workspace_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("workspace/pg: list: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]Record, 0, 8)
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, fmt.Errorf("workspace/pg: scan: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) Get(ctx context.Context, id string) (Record, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+workspaceColumns+` FROM workspaces WHERE workspace_id = $1`, id)
	r, err := scanRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("workspace/pg: get %s: %w", id, err)
	}
	return r, nil
}

func (s *PostgresStore) Ensure(ctx context.Context, rec Record) error {
	if rec.DataSourceID == "" {
		rec.DataSourceID = "pg-main"
	}
	if rec.LLMMode == "" {
		rec.LLMMode = LLMModeHybrid
	}
	if rec.DisplayName == "" {
		rec.DisplayName = rec.ID
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO workspaces (workspace_id, display_name, datasource_id, llm_mode, description, archived, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, FALSE, NOW(), NOW())
		ON CONFLICT (workspace_id) DO NOTHING`,
		rec.ID, rec.DisplayName, rec.DataSourceID, rec.LLMMode, rec.Description)
	return err
}

func (s *PostgresStore) Create(ctx context.Context, rec Record) (Record, error) {
	if rec.DataSourceID == "" {
		rec.DataSourceID = "pg-main"
	}
	if rec.LLMMode == "" {
		rec.LLMMode = LLMModeHybrid
	}
	row := s.db.QueryRowContext(ctx, `
		INSERT INTO workspaces (workspace_id, display_name, datasource_id, llm_mode, description, archived, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, FALSE, NOW(), NOW())
		RETURNING `+workspaceColumns,
		rec.ID, rec.DisplayName, rec.DataSourceID, rec.LLMMode, rec.Description)
	r, err := scanRecord(row)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return Record{}, ErrAlreadyExists
		}
		return Record{}, fmt.Errorf("workspace/pg: create %s: %w", rec.ID, err)
	}
	return r, nil
}

func (s *PostgresStore) Update(ctx context.Context, id string, patch Patch) (Record, error) {
	if patch.LLMMode != nil {
		if err := ValidateLLMMode(*patch.LLMMode); err != nil {
			return Record{}, err
		}
	}
	var dn, ds, lm, desc sql.NullString
	if patch.DisplayName != nil {
		dn = sql.NullString{String: strings.TrimSpace(*patch.DisplayName), Valid: true}
	}
	if patch.DataSourceID != nil && strings.TrimSpace(*patch.DataSourceID) != "" {
		ds = sql.NullString{String: strings.TrimSpace(*patch.DataSourceID), Valid: true}
	}
	if patch.LLMMode != nil {
		lm = sql.NullString{String: strings.TrimSpace(*patch.LLMMode), Valid: true}
	}
	if patch.Description != nil {
		desc = sql.NullString{String: strings.TrimSpace(*patch.Description), Valid: true}
	}
	row := s.db.QueryRowContext(ctx, `
		UPDATE workspaces
		   SET display_name  = COALESCE($2, display_name),
		       datasource_id = COALESCE($3, datasource_id),
		       llm_mode      = COALESCE($4, llm_mode),
		       description   = COALESCE($5, description),
		       updated_at    = NOW()
		 WHERE workspace_id = $1
		RETURNING `+workspaceColumns,
		id, dn, ds, lm, desc)
	r, err := scanRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("workspace/pg: update %s: %w", id, err)
	}
	return r, nil
}

func (s *PostgresStore) SetArchived(ctx context.Context, id string, archived bool) (Record, error) {
	row := s.db.QueryRowContext(ctx, `
		UPDATE workspaces
		   SET archived = $2, updated_at = NOW()
		 WHERE workspace_id = $1
		RETURNING `+workspaceColumns,
		id, archived)
	r, err := scanRecord(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, ErrNotFound
	}
	if err != nil {
		return Record{}, fmt.Errorf("workspace/pg: archive %s: %w", id, err)
	}
	return r, nil
}

type scanWsRow interface {
	Scan(dest ...any) error
}

func scanRecord(r scanWsRow) (Record, error) {
	var rec Record
	err := r.Scan(
		&rec.ID, &rec.DisplayName, &rec.DataSourceID, &rec.LLMMode,
		&rec.Description, &rec.Archived, &rec.CreatedAt, &rec.UpdatedAt,
	)
	return rec, err
}
