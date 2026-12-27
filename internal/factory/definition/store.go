package definition

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store sentinel errors.
var (
	ErrNotFound          = errors.New("not found")
	ErrConflict          = errors.New("conflict")
	ErrAliasExists       = errors.New("factory alias already exists")
	ErrWorkspaceMismatch = errors.New("snapshot workspace_id does not match factory workspace_id")
	ErrInvalidInput      = errors.New("invalid input")
)

const (
	crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	defaultListLimit  = 20
	maxListLimit      = 100
)

var (
	factoryIDRe    = regexp.MustCompile(`^fac_[0-9A-HJKMNP-TV-Z]{26}$`)
	definitionIDRe = regexp.MustCompile(`^fdef_[0-9A-HJKMNP-TV-Z]{26}$`)
	gitRepoRe      = regexp.MustCompile(`^github\.com:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$`)
	sha64LowerRe   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	sha40LowerRe   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Factory represents a row in the factories table.
type Factory struct {
	ID             string     `json:"id"`
	WorkspaceID    string     `json:"workspace_id"`
	Name           string     `json:"name"`
	Alias          string     `json:"alias"`
	Description    string     `json:"description,omitempty"`
	Source         string     `json:"source"`
	SyncMode       string     `json:"sync_mode"`
	GitRepo        string     `json:"git_repo,omitempty"`
	GitRef         string     `json:"git_ref"`
	GitPath        string     `json:"git_path"`
	DefinitionID   string     `json:"definition_id,omitempty"`
	LastSyncAt     *time.Time `json:"last_sync_at,omitempty"`
	LastSyncCommit string     `json:"last_sync_commit,omitempty"`
	LastSyncError  string     `json:"last_sync_error,omitempty"`
	Paused         bool       `json:"paused"`
	PausedAt       *time.Time `json:"paused_at,omitempty"`
	PausedBy       string     `json:"paused_by,omitempty"`
	PauseReason    string     `json:"pause_reason,omitempty"`
	CreatedBy      string     `json:"created_by"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// CreateFactoryInput carries parameters for CreateFactory.
type CreateFactoryInput struct {
	ID          string
	WorkspaceID string
	Name        string
	Alias       string
	Description string
	Source      string
	SyncMode    string
	GitRepo     string
	GitRef      string
	GitPath     string
	CreatedBy   string
}

// SyncStateUpdate carries fields updated by UpdateSyncState.
type SyncStateUpdate struct {
	LastSyncAt     time.Time
	LastSyncCommit string
	LastSyncError  string
}

// PostgresStore implements Store and F15 persistence operations backed by PostgreSQL (pgx/v5).
type PostgresStore struct {
	pool *pgxpool.Pool
}

var _ Store = (*PostgresStore)(nil)

// NewPostgresStore creates a PostgresStore using an existing pgxpool.Pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// BeginTx starts a database transaction for atomic definition apply/rollback flows.
func (s *PostgresStore) BeginTx(ctx context.Context) (pgx.Tx, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	return s.pool.Begin(ctx)
}

// NewFactoryID generates a ULID-backed factory ID ("fac_" + 26 Crockford Base32 chars).
func NewFactoryID() (string, error) {
	u, err := newULID(time.Now().UTC())
	if err != nil {
		return "", err
	}
	return "fac_" + u, nil
}

// NewDefinitionID generates a ULID-backed snapshot ID ("fdef_" + 26 Crockford Base32 chars).
func NewDefinitionID() (string, error) {
	u, err := newULID(time.Now().UTC())
	if err != nil {
		return "", err
	}
	return "fdef_" + u, nil
}

// IsValidFactoryID reports whether id matches ^fac_[0-9A-HJKMNP-TV-Z]{26}$.
func IsValidFactoryID(id string) bool { return factoryIDRe.MatchString(id) }

// IsValidDefinitionID reports whether id matches ^fdef_[0-9A-HJKMNP-TV-Z]{26}$.
func IsValidDefinitionID(id string) bool { return definitionIDRe.MatchString(id) }

// newULID encodes a 48-bit millisecond timestamp + 80-bit cryptographic randomness
// into a 26-character Crockford Base32 string without external dependencies.
func newULID(t time.Time) (string, error) {
	ms := uint64(t.UnixMilli())
	var raw [16]byte
	raw[0] = byte(ms >> 40)
	raw[1] = byte(ms >> 32)
	raw[2] = byte(ms >> 24)
	raw[3] = byte(ms >> 16)
	raw[4] = byte(ms >> 8)
	raw[5] = byte(ms)
	if _, err := rand.Read(raw[6:]); err != nil {
		return "", fmt.Errorf("generate ULID entropy: %w", err)
	}

	var out [26]byte
	out[0] = crockfordAlphabet[(raw[0]&224)>>5]
	out[1] = crockfordAlphabet[raw[0]&31]
	out[2] = crockfordAlphabet[(raw[1]&248)>>3]
	out[3] = crockfordAlphabet[((raw[1]&7)<<2)|((raw[2]&192)>>6)]
	out[4] = crockfordAlphabet[(raw[2]&62)>>1]
	out[5] = crockfordAlphabet[((raw[2]&1)<<4)|((raw[3]&240)>>4)]
	out[6] = crockfordAlphabet[((raw[3]&15)<<1)|((raw[4]&128)>>7)]
	out[7] = crockfordAlphabet[(raw[4]&124)>>2]
	out[8] = crockfordAlphabet[((raw[4]&3)<<3)|((raw[5]&224)>>5)]
	out[9] = crockfordAlphabet[raw[5]&31]
	out[10] = crockfordAlphabet[(raw[6]&248)>>3]
	out[11] = crockfordAlphabet[((raw[6]&7)<<2)|((raw[7]&192)>>6)]
	out[12] = crockfordAlphabet[(raw[7]&62)>>1]
	out[13] = crockfordAlphabet[((raw[7]&1)<<4)|((raw[8]&240)>>4)]
	out[14] = crockfordAlphabet[((raw[8]&15)<<1)|((raw[9]&128)>>7)]
	out[15] = crockfordAlphabet[(raw[9]&124)>>2]
	out[16] = crockfordAlphabet[((raw[9]&3)<<3)|((raw[10]&224)>>5)]
	out[17] = crockfordAlphabet[raw[10]&31]
	out[18] = crockfordAlphabet[(raw[11]&248)>>3]
	out[19] = crockfordAlphabet[((raw[11]&7)<<2)|((raw[12]&192)>>6)]
	out[20] = crockfordAlphabet[(raw[12]&62)>>1]
	out[21] = crockfordAlphabet[((raw[12]&1)<<4)|((raw[13]&240)>>4)]
	out[22] = crockfordAlphabet[((raw[13]&15)<<1)|((raw[14]&128)>>7)]
	out[23] = crockfordAlphabet[(raw[14]&124)>>2]
	out[24] = crockfordAlphabet[((raw[14]&3)<<3)|((raw[15]&224)>>5)]
	out[25] = crockfordAlphabet[raw[15]&31]
	return string(out[:]), nil
}

// Snapshot implements Store.Snapshot: loads an immutable definition snapshot by fdef ID.
func (s *PostgresStore) Snapshot(ctx context.Context, fdefID string) (Snapshot, error) {
	if s.pool == nil {
		return Snapshot{}, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if !IsValidDefinitionID(fdefID) {
		return Snapshot{}, ErrNotFound
	}
	const q = `
		SELECT id, factory_id, workspace_id, seq, sha256, schema_version, origin,
		       COALESCE(git_commit, ''), COALESCE(git_ref, ''), COALESCE(parent_definition_id, ''),
		       applied_by, applied_at, files, summary
		FROM factory_definitions
		WHERE id = $1`
	row := s.pool.QueryRow(ctx, q, fdefID)
	return scanSnapshot(row, true)
}

// ActiveDefinition implements Store.ActiveDefinition: loads the active snapshot for a factory.
func (s *PostgresStore) ActiveDefinition(ctx context.Context, factoryID string) (Snapshot, error) {
	if s.pool == nil {
		return Snapshot{}, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if !IsValidFactoryID(factoryID) {
		return Snapshot{}, ErrNotFound
	}
	const q = `
		SELECT d.id, d.factory_id, d.workspace_id, d.seq, d.sha256, d.schema_version, d.origin,
		       COALESCE(d.git_commit, ''), COALESCE(d.git_ref, ''), COALESCE(d.parent_definition_id, ''),
		       d.applied_by, d.applied_at, d.files, d.summary
		FROM factories f
		JOIN factory_definitions d ON d.id = f.definition_id
		WHERE f.id = $1`
	row := s.pool.QueryRow(ctx, q, factoryID)
	return scanSnapshot(row, true)
}

// CreateFactory validates and inserts a new factory metadata row.
func (s *PostgresStore) CreateFactory(ctx context.Context, in CreateFactoryInput) (Factory, error) {
	if s.pool == nil {
		return Factory{}, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	in, err := normalizeAndValidateFactoryInput(in)
	if err != nil {
		return Factory{}, err
	}
	if in.ID == "" {
		id, genErr := NewFactoryID()
		if genErr != nil {
			return Factory{}, genErr
		}
		in.ID = id
	}

	const q = `
		INSERT INTO factories (
			id, workspace_id, name, alias, description, source, sync_mode,
			git_repo, git_ref, git_path, created_by
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		RETURNING id, workspace_id, name, alias, COALESCE(description, ''), source, sync_mode,
		          COALESCE(git_repo, ''), git_ref, git_path, COALESCE(definition_id, ''),
		          last_sync_at, COALESCE(last_sync_commit, ''), COALESCE(last_sync_error, ''),
		          paused, paused_at, paused_by, pause_reason,
		          created_by, created_at, updated_at`
	row := s.pool.QueryRow(ctx, q,
		in.ID, in.WorkspaceID, in.Name, in.Alias, nullableText(in.Description),
		in.Source, in.SyncMode, nullableText(in.GitRepo), in.GitRef, in.GitPath, in.CreatedBy,
	)
	f, err := scanFactory(row)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "factories_workspace_alias_uidx" {
			return Factory{}, ErrAliasExists
		}
		return Factory{}, err
	}
	return f, nil
}

// CreateFactoryTx inserts a factory row inside an existing transaction so
// POST /factories with an attached definition is atomic (F15 §8, finding C2).
func (s *PostgresStore) CreateFactoryTx(ctx context.Context, tx pgx.Tx, in CreateFactoryInput) (Factory, error) {
	if tx == nil {
		return Factory{}, fmt.Errorf("%w: transaction is required", ErrInvalidInput)
	}
	in, err := normalizeAndValidateFactoryInput(in)
	if err != nil {
		return Factory{}, err
	}
	if in.ID == "" {
		id, genErr := NewFactoryID()
		if genErr != nil {
			return Factory{}, genErr
		}
		in.ID = id
	}
	const q = `
		INSERT INTO factories (
			id, workspace_id, name, alias, description, source, sync_mode,
			git_repo, git_ref, git_path, created_by
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)
		RETURNING id, workspace_id, name, alias, COALESCE(description, ''), source, sync_mode,
		          COALESCE(git_repo, ''), git_ref, git_path, COALESCE(definition_id, ''),
		          last_sync_at, COALESCE(last_sync_commit, ''), COALESCE(last_sync_error, ''),
		          paused, paused_at, paused_by, pause_reason,
		          created_by, created_at, updated_at`
	row := tx.QueryRow(ctx, q,
		in.ID, in.WorkspaceID, in.Name, in.Alias, nullableText(in.Description),
		in.Source, in.SyncMode, nullableText(in.GitRepo), in.GitRef, in.GitPath, in.CreatedBy,
	)
	f, err := scanFactory(row)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == "factories_workspace_alias_uidx" {
			return Factory{}, ErrAliasExists
		}
		return Factory{}, err
	}
	return f, nil
}

// GetFactory loads a factory by ID.
func (s *PostgresStore) GetFactory(ctx context.Context, factoryID string) (Factory, error) {
	if s.pool == nil {
		return Factory{}, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if !IsValidFactoryID(factoryID) {
		return Factory{}, ErrNotFound
	}
	const q = `
		SELECT id, workspace_id, name, alias, COALESCE(description, ''), source, sync_mode,
		       COALESCE(git_repo, ''), git_ref, git_path, COALESCE(definition_id, ''),
		       last_sync_at, COALESCE(last_sync_commit, ''), COALESCE(last_sync_error, ''),
		       paused, paused_at, paused_by, pause_reason,
		       created_by, created_at, updated_at
		FROM factories
		WHERE id = $1`
	return scanFactory(s.pool.QueryRow(ctx, q, factoryID))
}

// SetPaused toggles the factory-level kill switch (F15-Δ1).
func (s *PostgresStore) SetPaused(ctx context.Context, factoryID string, paused bool, actorID, reason string) (Factory, error) {
	if s.pool == nil {
		return Factory{}, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if !IsValidFactoryID(factoryID) {
		return Factory{}, ErrNotFound
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 500 {
		reason = reason[:500]
	}
	var (
		pausedAt *time.Time
		pausedBy string
	)
	if paused {
		now := time.Now().UTC()
		pausedAt = &now
		pausedBy = strings.TrimSpace(actorID)
	} else {
		reason = ""
	}
	const q = `
		UPDATE factories
		SET paused = $2,
		    paused_at = $3,
		    paused_by = $4,
		    pause_reason = $5,
		    updated_at = NOW()
		WHERE id = $1
		RETURNING id, workspace_id, name, alias, COALESCE(description, ''), source, sync_mode,
		          COALESCE(git_repo, ''), git_ref, git_path, COALESCE(definition_id, ''),
		          last_sync_at, COALESCE(last_sync_commit, ''), COALESCE(last_sync_error, ''),
		          paused, paused_at, paused_by, pause_reason,
		          created_by, created_at, updated_at`
	return scanFactory(s.pool.QueryRow(ctx, q, factoryID, paused, pausedAt, pausedBy, reason))
}

// ListFactories returns factories scoped to workspaceIDs ordered by created_at DESC, id DESC.
// An empty workspaceIDs slice fails closed and returns an empty slice.
func (s *PostgresStore) ListFactories(ctx context.Context, workspaceIDs []string, cursor string, limit int) ([]Factory, string, error) {
	if len(workspaceIDs) == 0 {
		return []Factory{}, "", nil
	}
	if s.pool == nil {
		return nil, "", fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	limit = clampLimit(limit)

	var (
		hasCursor bool
		curTime   time.Time
		curID     string
		err       error
	)
	if cursor != "" {
		curTime, curID, err = decodeFactoryCursor(cursor)
		if err != nil {
			return nil, "", fmt.Errorf("%w: invalid cursor", ErrInvalidInput)
		}
		hasCursor = true
	}

	var rows pgx.Rows
	if hasCursor {
		rows, err = s.pool.Query(ctx, `
			SELECT id, workspace_id, name, alias, COALESCE(description, ''), source, sync_mode,
			       COALESCE(git_repo, ''), git_ref, git_path, COALESCE(definition_id, ''),
			       last_sync_at, COALESCE(last_sync_commit, ''), COALESCE(last_sync_error, ''),
			       paused, paused_at, paused_by, pause_reason,
			       created_by, created_at, updated_at
			FROM factories
			WHERE workspace_id = ANY($1)
			  AND (created_at, id) < ($2, $3)
			ORDER BY created_at DESC, id DESC
			LIMIT $4`, workspaceIDs, curTime, curID, limit+1)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT id, workspace_id, name, alias, COALESCE(description, ''), source, sync_mode,
			       COALESCE(git_repo, ''), git_ref, git_path, COALESCE(definition_id, ''),
			       last_sync_at, COALESCE(last_sync_commit, ''), COALESCE(last_sync_error, ''),
			       paused, paused_at, paused_by, pause_reason,
			       created_by, created_at, updated_at
			FROM factories
			WHERE workspace_id = ANY($1)
			ORDER BY created_at DESC, id DESC
			LIMIT $2`, workspaceIDs, limit+1)
	}
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	items := make([]Factory, 0, limit)
	for rows.Next() {
		f, scanErr := scanFactory(rows)
		if scanErr != nil {
			return nil, "", scanErr
		}
		items = append(items, f)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[limit-1]
		nextCursor = encodeFactoryCursor(last.CreatedAt, last.ID)
	}
	return items, nextCursor, nil
}

// ListDefinitions returns definition snapshots for a factory ordered by seq DESC.
// Files JSONB is only decoded and returned when includeFiles is true.
func (s *PostgresStore) ListDefinitions(ctx context.Context, factoryID string, cursor string, limit int, includeFiles bool) ([]Snapshot, string, error) {
	if s.pool == nil {
		return nil, "", fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if !IsValidFactoryID(factoryID) {
		return []Snapshot{}, "", nil
	}
	limit = clampLimit(limit)

	var (
		hasCursor bool
		curSeq    int64
		err       error
	)
	if cursor != "" {
		curSeq, err = strconv.ParseInt(cursor, 10, 64)
		if err != nil || curSeq <= 0 {
			return nil, "", fmt.Errorf("%w: invalid seq cursor", ErrInvalidInput)
		}
		hasCursor = true
	}

	filesCol := "'[]'::jsonb"
	if includeFiles {
		filesCol = "files"
	}

	var rows pgx.Rows
	if hasCursor {
		q := fmt.Sprintf(`
			SELECT id, factory_id, workspace_id, seq, sha256, schema_version, origin,
			       COALESCE(git_commit, ''), COALESCE(git_ref, ''), COALESCE(parent_definition_id, ''),
			       applied_by, applied_at, %s, summary
			FROM factory_definitions
			WHERE factory_id = $1 AND seq < $2
			ORDER BY seq DESC
			LIMIT $3`, filesCol)
		rows, err = s.pool.Query(ctx, q, factoryID, curSeq, limit+1)
	} else {
		q := fmt.Sprintf(`
			SELECT id, factory_id, workspace_id, seq, sha256, schema_version, origin,
			       COALESCE(git_commit, ''), COALESCE(git_ref, ''), COALESCE(parent_definition_id, ''),
			       applied_by, applied_at, %s, summary
			FROM factory_definitions
			WHERE factory_id = $1
			ORDER BY seq DESC
			LIMIT $2`, filesCol)
		rows, err = s.pool.Query(ctx, q, factoryID, limit+1)
	}
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	items := make([]Snapshot, 0, limit)
	for rows.Next() {
		sn, scanErr := scanSnapshot(rows, includeFiles)
		if scanErr != nil {
			return nil, "", scanErr
		}
		items = append(items, sn)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		nextCursor = strconv.FormatInt(items[limit-1].Seq, 10)
	}
	return items, nextCursor, nil
}

// CreateDefinition inserts an immutable snapshot row within tx.
// It locks the factory row with SELECT ... FOR UPDATE to serialize seq allocation,
// enforces workspace_id equality with the factory, and ensures parent_definition_id
// (when set) belongs to the same factory.
func (s *PostgresStore) CreateDefinition(ctx context.Context, tx pgx.Tx, snap Snapshot, validatorVersion, message string) (Snapshot, error) {
	if tx == nil {
		return Snapshot{}, fmt.Errorf("%w: transaction is required", ErrInvalidInput)
	}
	if err := validateSnapshotInput(snap, validatorVersion); err != nil {
		return Snapshot{}, err
	}
	if snap.ID == "" {
		id, err := NewDefinitionID()
		if err != nil {
			return Snapshot{}, err
		}
		snap.ID = id
	}

	// Lock factory row to serialize seq allocation and verify workspace ownership.
	var factoryWorkspace string
	err := tx.QueryRow(ctx, `SELECT workspace_id FROM factories WHERE id = $1 FOR UPDATE`, snap.FactoryID).Scan(&factoryWorkspace)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, err
	}
	if snap.WorkspaceID != factoryWorkspace {
		return Snapshot{}, ErrWorkspaceMismatch
	}

	// Verify parent_definition_id belongs to the same factory (prevents cross-factory IDOR).
	if snap.ParentID != "" {
		var parentFactory string
		err := tx.QueryRow(ctx, `SELECT factory_id FROM factory_definitions WHERE id = $1`, snap.ParentID).Scan(&parentFactory)
		if errors.Is(err, pgx.ErrNoRows) || parentFactory != snap.FactoryID {
			return Snapshot{}, ErrNotFound
		}
		if err != nil {
			return Snapshot{}, err
		}
	}

	var nextSeq int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) + 1 FROM factory_definitions WHERE factory_id = $1`, snap.FactoryID).Scan(&nextSeq); err != nil {
		return Snapshot{}, err
	}

	files := snap.Files
	if files == nil {
		files = []File{}
	}
	filesJSON, err := json.Marshal(files)
	if err != nil {
		return Snapshot{}, fmt.Errorf("marshal files: %w", err)
	}
	summaryJSON, err := json.Marshal(snap.Summary)
	if err != nil {
		return Snapshot{}, fmt.Errorf("marshal summary: %w", err)
	}

	const ins = `
		INSERT INTO factory_definitions (
			id, factory_id, workspace_id, seq, sha256, schema_version, validator_version,
			origin, git_commit, git_ref, parent_definition_id, files, summary, applied_by, message
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
		RETURNING applied_at`
	var appliedAt time.Time
	err = tx.QueryRow(ctx, ins,
		snap.ID, snap.FactoryID, snap.WorkspaceID, nextSeq, snap.SHA256,
		snap.SchemaVersion, validatorVersion, snap.Origin,
		nullableText(snap.GitCommit), nullableText(snap.GitRef), nullableText(snap.ParentID),
		filesJSON, summaryJSON, snap.AppliedBy, nullableText(message),
	).Scan(&appliedAt)
	if err != nil {
		return Snapshot{}, err
	}

	snap.Seq = nextSeq
	snap.AppliedAt = appliedAt
	snap.Files = files
	return snap, nil
}

// SetActiveDefinition updates factories.definition_id inside tx after locking the factory row.
// When expectedActiveID is non-empty, it must match the current active definition_id or ErrConflict is returned.
// It also verifies fdefID belongs to factoryID.
func (s *PostgresStore) SetActiveDefinition(ctx context.Context, tx pgx.Tx, factoryID, fdefID, expectedActiveID string) error {
	if tx == nil {
		return fmt.Errorf("%w: transaction is required", ErrInvalidInput)
	}
	if !IsValidFactoryID(factoryID) || !IsValidDefinitionID(fdefID) {
		return ErrNotFound
	}

	var currentActive string
	err := tx.QueryRow(ctx, `SELECT COALESCE(definition_id, '') FROM factories WHERE id = $1 FOR UPDATE`, factoryID).Scan(&currentActive)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	if expectedActiveID != "" && currentActive != expectedActiveID {
		return ErrConflict
	}

	var defFactory string
	err = tx.QueryRow(ctx, `SELECT factory_id FROM factory_definitions WHERE id = $1`, fdefID).Scan(&defFactory)
	if errors.Is(err, pgx.ErrNoRows) || defFactory != factoryID {
		return ErrNotFound
	}
	if err != nil {
		return err
	}

	_, err = tx.Exec(ctx, `UPDATE factories SET definition_id = $2, updated_at = NOW() WHERE id = $1`, factoryID, fdefID)
	return err
}

// UpdateSyncState records the latest git sync attempt metadata on factories without changing definition_id.
func (s *PostgresStore) UpdateSyncState(ctx context.Context, factoryID string, update SyncStateUpdate) error {
	if s.pool == nil {
		return fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if !IsValidFactoryID(factoryID) {
		return ErrNotFound
	}
	if update.LastSyncCommit != "" && !sha40LowerRe.MatchString(update.LastSyncCommit) {
		return fmt.Errorf("%w: last_sync_commit must be 40 lowercase hex chars", ErrInvalidInput)
	}
	syncAt := update.LastSyncAt
	if syncAt.IsZero() {
		syncAt = time.Now().UTC()
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE factories
		SET last_sync_at = $2,
		    last_sync_commit = $3,
		    last_sync_error = $4,
		    updated_at = NOW()
		WHERE id = $1`,
		factoryID, syncAt, nullableText(update.LastSyncCommit), nullableText(update.LastSyncError),
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func normalizeAndValidateFactoryInput(in CreateFactoryInput) (CreateFactoryInput, error) {
	in.WorkspaceID = strings.TrimSpace(in.WorkspaceID)
	in.Name = strings.TrimSpace(in.Name)
	in.Alias = strings.ToLower(strings.TrimSpace(in.Alias))
	in.Source = strings.TrimSpace(in.Source)
	in.SyncMode = strings.TrimSpace(in.SyncMode)
	in.GitRepo = strings.TrimSpace(in.GitRepo)
	in.GitRef = strings.TrimSpace(in.GitRef)
	in.CreatedBy = strings.TrimSpace(in.CreatedBy)

	if in.ID != "" && !IsValidFactoryID(in.ID) {
		return in, fmt.Errorf("%w: invalid factory id", ErrInvalidInput)
	}
	if in.WorkspaceID == "" {
		return in, fmt.Errorf("%w: workspace_id is required", ErrInvalidInput)
	}
	if len(in.Name) < 1 || len(in.Name) > 120 {
		return in, fmt.Errorf("%w: name length must be 1..120", ErrInvalidInput)
	}
	if !aliasRe.MatchString(in.Alias) {
		return in, fmt.Errorf("%w: alias must match ^[a-z0-9][a-z0-9_-]{1,47}$", ErrInvalidInput)
	}
	if in.Source != "managed" && in.Source != "git" {
		return in, fmt.Errorf("%w: source must be 'managed' or 'git'", ErrInvalidInput)
	}
	if in.SyncMode == "" {
		in.SyncMode = "manual"
	}
	if in.SyncMode != "manual" && in.SyncMode != "on_merge" {
		return in, fmt.Errorf("%w: sync_mode must be 'manual' or 'on_merge'", ErrInvalidInput)
	}
	if in.Source == "git" {
		if !gitRepoRe.MatchString(in.GitRepo) {
			return in, fmt.Errorf("%w: git_repo must match github.com:<owner>/<repo>", ErrInvalidInput)
		}
	} else {
		if in.GitRepo != "" {
			return in, fmt.Errorf("%w: git_repo must be empty for managed factories", ErrInvalidInput)
		}
		if in.SyncMode != "manual" {
			return in, fmt.Errorf("%w: managed factories must use sync_mode 'manual'", ErrInvalidInput)
		}
	}
	if in.GitRef == "" {
		in.GitRef = "main"
	}
	if in.GitPath != "" {
		if errMsg := checkSafePath(in.GitPath); errMsg != "" {
			return in, fmt.Errorf("%w: invalid git_path: %s", ErrInvalidInput, errMsg)
		}
	}
	if in.CreatedBy == "" {
		return in, fmt.Errorf("%w: created_by is required", ErrInvalidInput)
	}
	return in, nil
}

func validateSnapshotInput(snap Snapshot, validatorVersion string) error {
	if snap.ID != "" && !IsValidDefinitionID(snap.ID) {
		return fmt.Errorf("%w: invalid definition id", ErrInvalidInput)
	}
	if !IsValidFactoryID(snap.FactoryID) {
		return fmt.Errorf("%w: invalid factory_id", ErrInvalidInput)
	}
	if strings.TrimSpace(snap.WorkspaceID) == "" {
		return fmt.Errorf("%w: workspace_id is required", ErrInvalidInput)
	}
	if !sha64LowerRe.MatchString(snap.SHA256) {
		return fmt.Errorf("%w: sha256 must be 64 lowercase hex chars", ErrInvalidInput)
	}
	if strings.TrimSpace(snap.SchemaVersion) == "" {
		return fmt.Errorf("%w: schema_version is required", ErrInvalidInput)
	}
	if strings.TrimSpace(validatorVersion) == "" {
		return fmt.Errorf("%w: validator_version is required", ErrInvalidInput)
	}
	switch snap.Origin {
	case "git":
		if !sha40LowerRe.MatchString(snap.GitCommit) {
			return fmt.Errorf("%w: git origin requires 40 lowercase hex git_commit", ErrInvalidInput)
		}
	case "managed", "rollback":
		if snap.GitCommit != "" {
			return fmt.Errorf("%w: non-git origin must not set git_commit", ErrInvalidInput)
		}
	default:
		return fmt.Errorf("%w: origin must be 'managed', 'git', or 'rollback'", ErrInvalidInput)
	}
	if snap.ParentID != "" && !IsValidDefinitionID(snap.ParentID) {
		return fmt.Errorf("%w: invalid parent_definition_id", ErrInvalidInput)
	}
	if strings.TrimSpace(snap.AppliedBy) == "" {
		return fmt.Errorf("%w: applied_by is required", ErrInvalidInput)
	}
	return nil
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanFactory(row rowScanner) (Factory, error) {
	var f Factory
	err := row.Scan(
		&f.ID, &f.WorkspaceID, &f.Name, &f.Alias, &f.Description, &f.Source, &f.SyncMode,
		&f.GitRepo, &f.GitRef, &f.GitPath, &f.DefinitionID,
		&f.LastSyncAt, &f.LastSyncCommit, &f.LastSyncError,
		&f.Paused, &f.PausedAt, &f.PausedBy, &f.PauseReason,
		&f.CreatedBy, &f.CreatedAt, &f.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Factory{}, ErrNotFound
	}
	return f, err
}

func scanSnapshot(row rowScanner, decodeFiles bool) (Snapshot, error) {
	var (
		sn          Snapshot
		filesRaw    []byte
		summaryRaw  []byte
	)
	err := row.Scan(
		&sn.ID, &sn.FactoryID, &sn.WorkspaceID, &sn.Seq, &sn.SHA256, &sn.SchemaVersion, &sn.Origin,
		&sn.GitCommit, &sn.GitRef, &sn.ParentID,
		&sn.AppliedBy, &sn.AppliedAt, &filesRaw, &summaryRaw,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Snapshot{}, ErrNotFound
	}
	if err != nil {
		return Snapshot{}, err
	}
	if decodeFiles && len(filesRaw) > 0 {
		if err := json.Unmarshal(filesRaw, &sn.Files); err != nil {
			return Snapshot{}, fmt.Errorf("unmarshal files: %w", err)
		}
	}
	if len(summaryRaw) > 0 {
		if err := json.Unmarshal(summaryRaw, &sn.Summary); err != nil {
			return Snapshot{}, fmt.Errorf("unmarshal summary: %w", err)
		}
	}
	return sn, nil
}

func clampLimit(limit int) int {
	if limit <= 0 {
		return defaultListLimit
	}
	if limit > maxListLimit {
		return maxListLimit
	}
	return limit
}

func nullableText(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func encodeFactoryCursor(createdAt time.Time, id string) string {
	return fmt.Sprintf("%d|%s", createdAt.UTC().UnixNano(), id)
}

func decodeFactoryCursor(cursor string) (time.Time, string, error) {
	parts := strings.SplitN(cursor, "|", 2)
	if len(parts) != 2 || !IsValidFactoryID(parts[1]) {
		return time.Time{}, "", ErrInvalidInput
	}
	ns, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, "", err
	}
	return time.Unix(0, ns).UTC(), parts[1], nil
}
