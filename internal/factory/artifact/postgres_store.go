package artifact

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

// PostgresArtifactStore persists artifact metadata in 0021.artificates.
// Idempotency keys are stored inside meta under "_idempotency_key" (no schema
// change to the shipped migration).
type PostgresArtifactStore struct {
	pool *pgxpool.Pool
}

func NewPostgresArtifactStore(pool *pgxpool.Pool) *PostgresArtifactStore {
	return &PostgresArtifactStore{pool: pool}
}

const selectArtifactCols = `id, workspace_id, factory_id, COALESCE(work_item_id,''),
	COALESCE(stage_run_id,''), COALESCE(improvement_id,''), kind, title,
	COALESCE(description,''), COALESCE(mime_type,''), COALESCE(size_bytes,0),
	COALESCE(sha256,''), COALESCE(storage_key,''), COALESCE(url,''), meta,
	created_by, created_at, expires_at, revoked_at, purged_at`

type rowScanner interface{ Scan(...any) error }

func scanArtifact(row rowScanner) (Artifact, error) {
	var a Artifact
	var meta []byte
	if err := row.Scan(&a.ID, &a.WorkspaceID, &a.FactoryID, &a.WorkItemID,
		&a.StageRunID, &a.ImprovementID, &a.Kind, &a.Title, &a.Description,
		&a.MimeType, &a.SizeBytes, &a.SHA256, &a.StorageKey, &a.URL, &meta,
		&a.CreatedBy, &a.CreatedAt, &a.ExpiresAt, &a.RevokedAt, &a.PurgedAt); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Artifact{}, ErrNotFound
		}
		return Artifact{}, err
	}
	a.Meta = map[string]any{}
	_ = json.Unmarshal(meta, &a.Meta)
	delete(a.Meta, "_idempotency_key")
	return a, nil
}

func (s *PostgresArtifactStore) Create(ctx context.Context, a Artifact) error {
	meta := map[string]any{}
	for k, v := range a.Meta {
		meta[k] = v
	}
	mb, _ := json.Marshal(meta)
	_, err := s.pool.Exec(ctx, `INSERT INTO artifacts
		(id, workspace_id, factory_id, work_item_id, stage_run_id, improvement_id,
		 kind, title, description, mime_type, size_bytes, sha256, storage_key,
		 url, meta, created_by, created_at, expires_at, revoked_at)
		VALUES ($1,$2,$3,NULLIF($4,''),NULLIF($5,''),NULLIF($6,''),$7,$8,NULLIF($9,''),
		        NULLIF($10,''),NULLIF($11,0),NULLIF($12,''),NULLIF($13,''),NULLIF($14,''),
		        $15,$16,$17,$18,$19)`,
		a.ID, a.WorkspaceID, a.FactoryID, a.WorkItemID, a.StageRunID, a.ImprovementID,
		a.Kind, a.Title, a.Description, a.MimeType, a.SizeBytes, a.SHA256, a.StorageKey,
		a.URL, mb, a.CreatedBy, a.CreatedAt, a.ExpiresAt, a.RevokedAt)
	return err
}

func (s *PostgresArtifactStore) Get(ctx context.Context, id string) (Artifact, error) {
	return scanArtifact(s.pool.QueryRow(ctx, `SELECT `+selectArtifactCols+` FROM artifacts WHERE id=$1`, id))
}

func (s *PostgresArtifactStore) BySHA256(ctx context.Context, factoryID, sha string) (Artifact, error) {
	return scanArtifact(s.pool.QueryRow(ctx, `SELECT `+selectArtifactCols+
		` FROM artifacts WHERE factory_id=$1 AND sha256=$2 AND revoked_at IS NULL AND purged_at IS NULL LIMIT 1`, factoryID, sha))
}

func (s *PostgresArtifactStore) ByIdempotencyKey(ctx context.Context, factoryID, key string) (Artifact, error) {
	return scanArtifact(s.pool.QueryRow(ctx, `SELECT `+selectArtifactCols+
		` FROM artifacts WHERE factory_id=$1 AND meta->>'_idempotency_key'=$2 AND revoked_at IS NULL AND purged_at IS NULL LIMIT 1`, factoryID, key))
}

func (s *PostgresArtifactStore) SaveIdempotencyKey(ctx context.Context, factoryID, key, artifactID string) error {
	_, err := s.pool.Exec(ctx, `UPDATE artifacts SET meta = meta || jsonb_build_object('_idempotency_key', $3::text)
		WHERE id=$1 AND factory_id=$2`, artifactID, factoryID, key)
	return err
}

// buildArtifactListQuery builds explicit SQL without optional `($n = '' OR col = $n)`
// predicates so PostgreSQL 18+ prepared statements (plan_cache_mode=auto) keep
// composite index scans and omit the correlated cursor subquery when unpaginated.
func buildArtifactListQuery(f ListFilter, limit int) (string, []any) {
	var b strings.Builder
	b.Grow(256)
	b.WriteString(`SELECT `)
	b.WriteString(selectArtifactCols)
	b.WriteString(` FROM artifacts WHERE revoked_at IS NULL AND purged_at IS NULL`)
	args := make([]any, 0, 5)
	if f.FactoryID != "" {
		args = append(args, f.FactoryID)
		fmt.Fprintf(&b, ` AND factory_id=$%d`, len(args))
	}
	if f.WorkItemID != "" {
		args = append(args, f.WorkItemID)
		fmt.Fprintf(&b, ` AND work_item_id=$%d`, len(args))
	}
	if f.Kind != "" {
		args = append(args, f.Kind)
		fmt.Fprintf(&b, ` AND kind=$%d`, len(args))
	}
	if f.Cursor != "" {
		args = append(args, f.Cursor)
		fmt.Fprintf(&b, ` AND (created_at, id) < (SELECT created_at, id FROM artifacts WHERE id=$%d)`, len(args))
	}
	args = append(args, limit)
	fmt.Fprintf(&b, ` ORDER BY created_at DESC, id ASC LIMIT $%d`, len(args))
	return b.String(), args
}

func (s *PostgresArtifactStore) List(ctx context.Context, f ListFilter) ([]Artifact, string, error) {
	limit := f.Limit
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	query, args := buildArtifactListQuery(f, limit)
	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()
	out := []Artifact{}
	for rows.Next() {
		a, serr := scanArtifact(rows)
		if serr != nil {
			return nil, "", serr
		}
		out = append(out, a)
	}
	next := ""
	if len(out) == limit {
		next = out[len(out)-1].ID
	}
	return out, next, rows.Err()
}

func (s *PostgresArtifactStore) Revoke(ctx context.Context, id string, at time.Time) (Artifact, error) {
	return scanArtifact(s.pool.QueryRow(ctx, `UPDATE artifacts SET revoked_at=$2 WHERE id=$1 RETURNING `+selectArtifactCols, id, at))
}

func (s *PostgresArtifactStore) Purge(ctx context.Context, id string, at time.Time) (Artifact, error) {
	return scanArtifact(s.pool.QueryRow(ctx, `UPDATE artifacts SET purged_at=$2 WHERE id=$1 RETURNING `+selectArtifactCols, id, at))
}

// Usage reports the active artifact count and total bytes for a factory (F20-F5).
func (s *PostgresArtifactStore) Usage(ctx context.Context, factoryID string) (int, int64, error) {
	var count int
	var bytes int64
	err := s.pool.QueryRow(ctx, `SELECT count(*)::int, COALESCE(SUM(size_bytes),0)::bigint
		FROM artifacts WHERE factory_id=$1 AND revoked_at IS NULL AND purged_at IS NULL`, factoryID).Scan(&count, &bytes)
	return count, bytes, err
}

// CountActiveBySHA counts active artifacts still referencing a blob (F20-F5 GC).
func (s *PostgresArtifactStore) CountActiveBySHA(ctx context.Context, sha string) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*)::int FROM artifacts
		WHERE sha256=$1 AND revoked_at IS NULL AND purged_at IS NULL`, sha).Scan(&n)
	return n, err
}

// Expire marks artifacts past expires_at revoked and returns the newly expired rows.
func (s *PostgresArtifactStore) Expire(ctx context.Context, now time.Time) ([]Artifact, error) {
	rows, err := s.pool.Query(ctx, `UPDATE artifacts SET revoked_at=$1
		WHERE id IN (SELECT id FROM artifacts
		             WHERE revoked_at IS NULL AND purged_at IS NULL
		               AND expires_at IS NOT NULL AND expires_at <= $1
		             LIMIT 200)
		RETURNING `+selectArtifactCols, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Artifact{}
	for rows.Next() {
		a, serr := scanArtifact(rows)
		if serr != nil {
			return nil, serr
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
