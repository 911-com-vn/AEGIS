package workitem

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/factory/definition"
)

const (
	ulidAlphabet        = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	defaultListItemsCap = 50
	maxListItemsCap     = 200
	defaultEventCap     = 200
	maxEventCap         = 500
	defaultMessageCap   = 100
	maxMessageCap       = 200
	defaultTickBatch    = 50
)

var (
	wiIDRe   = regexp.MustCompile(`^wi_[0-9A-HJKMNP-TV-Z]{26}$`)
	stgrIDRe = regexp.MustCompile(`^stgr_[0-9A-HJKMNP-TV-Z]{26}$`)
	gateIDRe = regexp.MustCompile(`^gate_[0-9A-HJKMNP-TV-Z]{26}$`)
	devIDRe  = regexp.MustCompile(`^dev_[0-9A-HJKMNP-TV-Z]{26}$`)
	runIDRe  = regexp.MustCompile(`^run_[0-9A-HJKMNP-TV-Z]{26}$`)
	tskIDRe  = regexp.MustCompile(`^tsk_[0-9A-HJKMNP-TV-Z]{26}$`)
)

type ctxKey int

const (
	txCtxKey ctxKey = iota + 1
	wiIDCtxKey
)

// WithTx attaches a pgx.Tx to ctx so Store calls share one transaction.
func WithTx(ctx context.Context, tx pgx.Tx) context.Context {
	return context.WithValue(ctx, txCtxKey, tx)
}

// TxFromContext returns the pgx.Tx attached to ctx, if any.
func TxFromContext(ctx context.Context) (pgx.Tx, bool) {
	tx, ok := ctx.Value(txCtxKey).(pgx.Tx)
	return tx, ok && tx != nil
}

// WithWorkItemID attaches a work_item_id to ctx (used by AppendEvent since Event
// does not carry a WorkItemID field in types.go).
func WithWorkItemID(ctx context.Context, wiID string) context.Context {
	return context.WithValue(ctx, wiIDCtxKey, wiID)
}

// WorkItemIDFromContext returns the work_item_id attached to ctx, if any.
func WorkItemIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(wiIDCtxKey).(string)
	return v
}

type queryRunner interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// PostgresStore implements workitem.Store backed by PostgreSQL (pgx/v5).
type PostgresStore struct {
	pool *pgxpool.Pool

	tickMu    sync.Mutex
	tickAfter string // the last work item of the previous batch
}

var _ Store = (*PostgresStore)(nil)

// NewPostgresStore creates a PostgresStore backed by pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// BeginTx starts a new database transaction.
func (s *PostgresStore) BeginTx(ctx context.Context) (pgx.Tx, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("%w: database pool is nil", ErrInvalidRequest)
	}
	return s.pool.Begin(ctx)
}

func (s *PostgresStore) runner(ctx context.Context) (queryRunner, error) {
	if tx, ok := TxFromContext(ctx); ok {
		return tx, nil
	}
	if s.pool == nil {
		return nil, fmt.Errorf("%w: database pool is nil", ErrInvalidRequest)
	}
	return s.pool, nil
}

// ID generators (Crockford Base32 ULID, 26 chars, zero external dependencies).
func NewWorkItemID() (string, error)     { return newPrefixedULID("wi_") }
func NewStageRunID() (string, error)     { return newPrefixedULID("stgr_") }
func NewGateDecisionID() (string, error) { return newPrefixedULID("gate_") }
func NewEvidenceID() (string, error)     { return newPrefixedULID("dev_") }
func NewRunID() (string, error)          { return newPrefixedULID("run_") }
func NewTaskID() (string, error)         { return newPrefixedULID("tsk_") }

func newPrefixedULID(prefix string) (string, error) {
	ms := uint64(time.Now().UTC().UnixMilli())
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
	out[0] = ulidAlphabet[(raw[0]&224)>>5]
	out[1] = ulidAlphabet[raw[0]&31]
	out[2] = ulidAlphabet[(raw[1]&248)>>3]
	out[3] = ulidAlphabet[((raw[1]&7)<<2)|((raw[2]&192)>>6)]
	out[4] = ulidAlphabet[(raw[2]&62)>>1]
	out[5] = ulidAlphabet[((raw[2]&1)<<4)|((raw[3]&240)>>4)]
	out[6] = ulidAlphabet[((raw[3]&15)<<1)|((raw[4]&128)>>7)]
	out[7] = ulidAlphabet[(raw[4]&124)>>2]
	out[8] = ulidAlphabet[((raw[4]&3)<<3)|((raw[5]&224)>>5)]
	out[9] = ulidAlphabet[raw[5]&31]
	out[10] = ulidAlphabet[(raw[6]&248)>>3]
	out[11] = ulidAlphabet[((raw[6]&7)<<2)|((raw[7]&192)>>6)]
	out[12] = ulidAlphabet[(raw[7]&62)>>1]
	out[13] = ulidAlphabet[((raw[7]&1)<<4)|((raw[8]&240)>>4)]
	out[14] = ulidAlphabet[((raw[8]&15)<<1)|((raw[9]&128)>>7)]
	out[15] = ulidAlphabet[(raw[9]&124)>>2]
	out[16] = ulidAlphabet[((raw[9]&3)<<3)|((raw[10]&224)>>5)]
	out[17] = ulidAlphabet[raw[10]&31]
	out[18] = ulidAlphabet[(raw[11]&248)>>3]
	out[19] = ulidAlphabet[((raw[11]&7)<<2)|((raw[12]&192)>>6)]
	out[20] = ulidAlphabet[(raw[12]&62)>>1]
	out[21] = ulidAlphabet[((raw[12]&1)<<4)|((raw[13]&240)>>4)]
	out[22] = ulidAlphabet[((raw[13]&15)<<1)|((raw[14]&128)>>7)]
	out[23] = ulidAlphabet[(raw[14]&124)>>2]
	out[24] = ulidAlphabet[((raw[14]&3)<<3)|((raw[15]&224)>>5)]
	out[25] = ulidAlphabet[raw[15]&31]
	return prefix + string(out[:]), nil
}

// Snapshot reads an immutable F15 snapshot from factory_definitions and verifies
// it belongs to the owning factory's workspace.
func (s *PostgresStore) Snapshot(ctx context.Context, fdefID string) (definition.Snapshot, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return definition.Snapshot{}, err
	}
	if !definition.IsValidDefinitionID(fdefID) {
		return definition.Snapshot{}, ErrNotFound
	}
	var (
		sn         definition.Snapshot
		facWS      string
		filesRaw   []byte
		summaryRaw []byte
	)
	err = q.QueryRow(ctx, `
		SELECT d.id, d.factory_id, d.workspace_id, d.seq, d.sha256, d.schema_version, d.origin,
		       COALESCE(d.git_commit, ''), COALESCE(d.git_ref, ''), COALESCE(d.parent_definition_id, ''),
		       d.applied_by, d.applied_at, d.files, d.summary, f.workspace_id
		FROM factory_definitions d
		JOIN factories f ON f.id = d.factory_id
		WHERE d.id = $1`, fdefID).Scan(
		&sn.ID, &sn.FactoryID, &sn.WorkspaceID, &sn.Seq, &sn.SHA256, &sn.SchemaVersion, &sn.Origin,
		&sn.GitCommit, &sn.GitRef, &sn.ParentID,
		&sn.AppliedBy, &sn.AppliedAt, &filesRaw, &summaryRaw, &facWS,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return definition.Snapshot{}, ErrNotFound
	}
	if err != nil {
		return definition.Snapshot{}, err
	}
	if sn.WorkspaceID != facWS {
		return definition.Snapshot{}, ErrSnapshotMismatch
	}
	if len(filesRaw) > 0 {
		if err := json.Unmarshal(filesRaw, &sn.Files); err != nil {
			return definition.Snapshot{}, fmt.Errorf("unmarshal snapshot files: %w", err)
		}
	}
	if len(summaryRaw) > 0 {
		if err := json.Unmarshal(summaryRaw, &sn.Summary); err != nil {
			return definition.Snapshot{}, fmt.Errorf("unmarshal snapshot summary: %w", err)
		}
	}
	return sn, nil
}

// ActiveDefinition reads the active F15 snapshot for factoryID and checks workspace equality.
func (s *PostgresStore) ActiveDefinition(ctx context.Context, factoryID string) (definition.Snapshot, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return definition.Snapshot{}, err
	}
	if !definition.IsValidFactoryID(factoryID) {
		return definition.Snapshot{}, ErrFactoryNotFound
	}
	var (
		sn         definition.Snapshot
		facWS      string
		filesRaw   []byte
		summaryRaw []byte
	)
	err = q.QueryRow(ctx, `
		SELECT d.id, d.factory_id, d.workspace_id, d.seq, d.sha256, d.schema_version, d.origin,
		       COALESCE(d.git_commit, ''), COALESCE(d.git_ref, ''), COALESCE(d.parent_definition_id, ''),
		       d.applied_by, d.applied_at, d.files, d.summary, f.workspace_id
		FROM factories f
		JOIN factory_definitions d ON d.id = f.definition_id
		WHERE f.id = $1`, factoryID).Scan(
		&sn.ID, &sn.FactoryID, &sn.WorkspaceID, &sn.Seq, &sn.SHA256, &sn.SchemaVersion, &sn.Origin,
		&sn.GitCommit, &sn.GitRef, &sn.ParentID,
		&sn.AppliedBy, &sn.AppliedAt, &filesRaw, &summaryRaw, &facWS,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return definition.Snapshot{}, ErrNotFound
	}
	if err != nil {
		return definition.Snapshot{}, err
	}
	if sn.WorkspaceID != facWS {
		return definition.Snapshot{}, ErrSnapshotMismatch
	}
	if len(filesRaw) > 0 {
		if err := json.Unmarshal(filesRaw, &sn.Files); err != nil {
			return definition.Snapshot{}, fmt.Errorf("unmarshal snapshot files: %w", err)
		}
	}
	if len(summaryRaw) > 0 {
		if err := json.Unmarshal(summaryRaw, &sn.Summary); err != nil {
			return definition.Snapshot{}, fmt.Errorf("unmarshal snapshot summary: %w", err)
		}
	}
	return sn, nil
}

// CreateIdempotent inserts a work item using ON CONFLICT (factory_id, idempotency_key) DO NOTHING
// and replays the existing row when the key already exists.
// Returns (item, replayed, err).
func (s *PostgresStore) CreateIdempotent(ctx context.Context, wi WorkItem) (WorkItem, bool, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return WorkItem{}, false, err
	}
	if wi.ID == "" {
		id, genErr := NewWorkItemID()
		if genErr != nil {
			return WorkItem{}, false, genErr
		}
		wi.ID = id
	}
	if wi.BudgetTaskID == "" {
		tid, genErr := NewTaskID()
		if genErr != nil {
			return WorkItem{}, false, genErr
		}
		wi.BudgetTaskID = tid
	}
	if wi.State == "" {
		wi.State = StateQueued
	}
	if !wiIDRe.MatchString(wi.ID) {
		return WorkItem{}, false, fmt.Errorf("%w: invalid work_item id", ErrInvalidRequest)
	}
	if !tskIDRe.MatchString(wi.BudgetTaskID) {
		return WorkItem{}, false, fmt.Errorf("%w: invalid budget_task_id", ErrInvalidRequest)
	}

	sourceRefJSON, err := marshalJSONObject(wi.SourceRef)
	if err != nil {
		return WorkItem{}, false, err
	}
	scopeJSON, err := marshalJSONScope(wi.CurrentScope)
	if err != nil {
		return WorkItem{}, false, err
	}
	resultJSON, err := marshalJSONObject(wi.Result)
	if err != nil {
		return WorkItem{}, false, err
	}

	row := q.QueryRow(ctx, `
		INSERT INTO work_items (
			id, factory_id, workspace_id, definition_snapshot_id, source, source_ref,
			idempotency_key, title, body, state, current_stage, current_scope,
			state_version, active_stage_run_id, budget_task_id, budget_limit_tenths,
			result, created_by
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18)
		ON CONFLICT (factory_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
		RETURNING `+workItemCols,
		wi.ID, wi.FactoryID, wi.WorkspaceID, wi.DefinitionSnapshotID, wi.Source, sourceRefJSON,
		nullableStr(wi.IdempotencyKey), wi.Title, wi.Body, wi.State, nullableStr(wi.CurrentStage), scopeJSON,
		wi.StateVersion, nullableStr(wi.ActiveStageRunID), wi.BudgetTaskID, wi.BudgetLimitTenths,
		resultJSON, wi.CreatedBy,
	)
	created, err := scanWorkItem(row)
	if err == nil {
		return created, false, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return WorkItem{}, false, err
	}
	// Conflict on idempotency_key: replay existing row.
	if wi.IdempotencyKey == "" {
		return WorkItem{}, false, fmt.Errorf("%w: insert returned no row without idempotency_key", ErrInvalidRequest)
	}
	existing, selErr := scanWorkItem(q.QueryRow(ctx,
		`SELECT `+workItemCols+` FROM work_items WHERE factory_id = $1 AND idempotency_key = $2`,
		wi.FactoryID, wi.IdempotencyKey,
	))
	if selErr != nil {
		return WorkItem{}, false, selErr
	}
	return existing, true, nil
}

const workItemCols = `id, factory_id, workspace_id, definition_snapshot_id, source, source_ref,
	COALESCE(idempotency_key, ''), title, body, state, COALESCE(current_stage, ''), current_scope,
	state_version, COALESCE(active_stage_run_id, ''), budget_task_id, budget_limit_tenths,
	result, created_by, created_at, updated_at, terminal_at`

// Get loads a single work item by ID.
func (s *PostgresStore) Get(ctx context.Context, id string) (WorkItem, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return WorkItem{}, err
	}
	if !wiIDRe.MatchString(id) {
		return WorkItem{}, ErrNotFound
	}
	return scanWorkItem(q.QueryRow(ctx, `SELECT `+workItemCols+` FROM work_items WHERE id = $1`, id))
}

// Lock acquires a row lock (SELECT ... FOR NO KEY UPDATE) on a work item.
// FOR NO KEY UPDATE serializes concurrent work-item transitions while remaining
// compatible with FK FOR KEY SHARE checks from worker_snapshots / worker_invocations.
func (s *PostgresStore) Lock(ctx context.Context, id string) (WorkItem, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return WorkItem{}, err
	}
	if !wiIDRe.MatchString(id) {
		return WorkItem{}, ErrNotFound
	}
	return scanWorkItem(q.QueryRow(ctx, `SELECT `+workItemCols+` FROM work_items WHERE id = $1 FOR NO KEY UPDATE`, id))
}

// List returns work items for factoryID filtered by optional state/source, ordered by created_at DESC, id DESC.
func (s *PostgresStore) List(ctx context.Context, factoryID, state, source, cursor string, limit int) ([]WorkItem, string, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, "", err
	}
	limit = clampCap(limit, defaultListItemsCap, maxListItemsCap)

	var (
		args  []any
		conds []string
	)
	args = append(args, factoryID)
	conds = append(conds, fmt.Sprintf("factory_id = $%d", len(args)))

	if state != "" {
		args = append(args, state)
		conds = append(conds, fmt.Sprintf("state = $%d", len(args)))
	}
	if source != "" {
		args = append(args, source)
		conds = append(conds, fmt.Sprintf("source = $%d", len(args)))
	}
	if cursor != "" {
		curTS, curID, decErr := decodeWorkItemCursor(cursor)
		if decErr != nil {
			return nil, "", fmt.Errorf("%w: invalid cursor", ErrInvalidRequest)
		}
		args = append(args, curTS, curID)
		conds = append(conds, fmt.Sprintf("(created_at, id) < ($%d, $%d)", len(args)-1, len(args)))
	}

	args = append(args, limit+1)
	sqlText := fmt.Sprintf(`SELECT %s FROM work_items WHERE %s ORDER BY created_at DESC, id DESC LIMIT $%d`,
		workItemCols, strings.Join(conds, " AND "), len(args))

	rows, err := q.Query(ctx, sqlText, args...)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close()

	items := make([]WorkItem, 0, limit)
	for rows.Next() {
		wi, scanErr := scanWorkItem(rows)
		if scanErr != nil {
			return nil, "", scanErr
		}
		items = append(items, wi)
	}
	if err := rows.Err(); err != nil {
		return nil, "", err
	}

	var nextCursor string
	if len(items) > limit {
		items = items[:limit]
		last := items[limit-1]
		nextCursor = encodeWorkItemCursor(last.CreatedAt, last.ID)
	}
	return items, nextCursor, nil
}

// Save persists mutable state fields of a work item and increments state_version.
func (s *PostgresStore) Save(ctx context.Context, wi WorkItem) error {
	q, err := s.runner(ctx)
	if err != nil {
		return err
	}
	scopeJSON, err := marshalJSONScope(wi.CurrentScope)
	if err != nil {
		return err
	}
	resultJSON, err := marshalJSONObject(wi.Result)
	if err != nil {
		return err
	}
	tag, err := q.Exec(ctx, `
		UPDATE work_items
		SET state = $2,
		    current_stage = $3,
		    current_scope = $4,
		    state_version = state_version + 1,
		    active_stage_run_id = $5,
		    budget_limit_tenths = $6,
		    result = $7,
		    updated_at = NOW(),
		    terminal_at = $8
		WHERE id = $1`,
		wi.ID, wi.State, nullableStr(wi.CurrentStage), scopeJSON,
		nullableStr(wi.ActiveStageRunID), wi.BudgetLimitTenths,
		resultJSON, wi.TerminalAt,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

const stageRunCols = `id, work_item_id, stage, kind, COALESCE(purpose, ''), worker, COALESCE(subject_stage_run_id, ''), COALESCE(branch, ''), attempt,
	run_id, task_id, lane, COALESCE(session_key, ''), state, COALESCE(prompt_sha256, ''),
	started_at, ended_at, output_json, COALESCE(output_text, ''), COALESCE(error_code, ''),
	COALESCE(error_message, ''), COALESCE(failure_fingerprint, ''), COALESCE(failure_tail, ''),
	COALESCE(brake_reason, ''), COALESCE(context_mode, ''), created_at`

// CreateStageRun inserts a new stage_runs row.
func (s *PostgresStore) CreateStageRun(ctx context.Context, sr StageRun) error {
	q, err := s.runner(ctx)
	if err != nil {
		return err
	}
	if sr.ID == "" {
		id, genErr := NewStageRunID()
		if genErr != nil {
			return genErr
		}
		sr.ID = id
	}
	if sr.RunID == "" {
		rid, genErr := NewRunID()
		if genErr != nil {
			return genErr
		}
		sr.RunID = rid
	}
	if !stgrIDRe.MatchString(sr.ID) {
		return fmt.Errorf("%w: invalid stage_run id", ErrInvalidRequest)
	}
	if !runIDRe.MatchString(sr.RunID) {
		return fmt.Errorf("%w: invalid run_id", ErrInvalidRequest)
	}
	if !tskIDRe.MatchString(sr.TaskID) {
		return fmt.Errorf("%w: invalid task_id", ErrInvalidRequest)
	}
	if sr.Attempt <= 0 {
		sr.Attempt = 1
	}
	if sr.Lane == "" {
		sr.Lane = "slow"
	}
	if sr.State == "" {
		sr.State = StateQueued
	}
	var outJSON any
	if sr.OutputJSON != nil {
		b, mErr := json.Marshal(sr.OutputJSON)
		if mErr != nil {
			return mErr
		}
		outJSON = b
	}
	_, err = q.Exec(ctx, `
		INSERT INTO stage_runs (
			id, work_item_id, stage, kind, purpose, worker, attempt,
			run_id, task_id, lane, session_key, state, prompt_sha256,
			started_at, ended_at, output_json, output_text, error_code, error_message,
			subject_stage_run_id, branch, failure_fingerprint, failure_tail, brake_reason, context_mode
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25)`,
		sr.ID, sr.WorkItemID, sr.Stage, sr.Kind, nullableStr(sr.Purpose), sr.Worker, sr.Attempt,
		sr.RunID, sr.TaskID, sr.Lane, nullableStr(sr.SessionKey), sr.State, nullableStr(sr.PromptSHA256),
		sr.StartedAt, sr.EndedAt, outJSON, nullableStr(sr.OutputText), nullableStr(sr.ErrorCode), nullableStr(sr.ErrorMessage),
		nullableStr(sr.SubjectStageRunID), sr.Branch, sr.FailureFingerprint, sr.FailureTail, sr.BrakeReason, sr.ContextMode,
	)
	return err
}

// RecordStageRunBrake persists loop-brake diagnostics on a failed stage run.
func (s *PostgresStore) RecordStageRunBrake(ctx context.Context, stageRunID, fingerprint, tail, brakeReason string) error {
	q, err := s.runner(ctx)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `
		UPDATE stage_runs
		SET failure_fingerprint = $2, failure_tail = $3, brake_reason = $4
		WHERE id = $1`,
		stageRunID, fingerprint, tail, brakeReason,
	)
	return err
}

// ListStageRuns returns every run of the work item, oldest first.
func (s *PostgresStore) ListStageRuns(ctx context.Context, wiID string) ([]StageRun, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `SELECT `+stageRunCols+` FROM stage_runs WHERE work_item_id = $1 ORDER BY created_at, id`, wiID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StageRun
	for rows.Next() {
		sr, err := scanStageRun(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sr)
	}
	return out, rows.Err()
}

// ClaimBranch reserves repo:branch for wiID; claiming it again is a no-op.
func (s *PostgresStore) ClaimBranch(ctx context.Context, repo, branch, wiID string) error {
	q, err := s.runner(ctx)
	if err != nil {
		return err
	}
	tag, err := q.Exec(ctx, `
		INSERT INTO work_item_branch_claims (claim_key, work_item_id) VALUES ($1, $2)
		ON CONFLICT (claim_key) DO UPDATE SET work_item_id = EXCLUDED.work_item_id
		WHERE work_item_branch_claims.work_item_id = EXCLUDED.work_item_id`, claimKey(repo, branch), wiID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("branch %s already claimed by another work item", branch)
	}
	return nil
}

// ReleaseBranches drops every branch claim of the work item.
func (s *PostgresStore) ReleaseBranches(ctx context.Context, wiID string) error {
	q, err := s.runner(ctx)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `DELETE FROM work_item_branch_claims WHERE work_item_id = $1`, wiID)
	return err
}

// GetStageRun loads a stage run by ID.
func (s *PostgresStore) GetStageRun(ctx context.Context, id string) (StageRun, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return StageRun{}, err
	}
	if !stgrIDRe.MatchString(id) {
		return StageRun{}, ErrNotFound
	}
	return scanStageRun(q.QueryRow(ctx, `SELECT `+stageRunCols+` FROM stage_runs WHERE id = $1`, id))
}

// ActiveStageRun returns the live (queued or running) stage run for wiID, or (nil, nil) if none.
func (s *PostgresStore) ActiveStageRun(ctx context.Context, wiID string) (*StageRun, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	sr, err := scanStageRun(q.QueryRow(ctx, `
		SELECT `+stageRunCols+` FROM stage_runs
		WHERE work_item_id = $1 AND state IN ('queued','running')
		ORDER BY created_at DESC
		LIMIT 1`, wiID))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sr, nil
}

// ClaimStageRunTerminal atomically transitions a live stage run to a terminal state.
// Returns (nil, nil) if the stage run was already terminal (no-op for duplicate hooks/ticks).
func (s *PostgresStore) MarkStageRunRunning(ctx context.Context, id string) error {
	q, err := s.runner(ctx)
	if err != nil {
		return err
	}
	_, err = q.Exec(ctx, `UPDATE stage_runs SET state = 'running' WHERE id = $1 AND state = 'queued'`, id)
	return err
}

func (s *PostgresStore) ClaimStageRunTerminal(ctx context.Context, id, state, outputText string, outputJSON map[string]any, errCode, errMsg string) (*StageRun, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	var outRaw any
	if outputJSON != nil {
		b, mErr := json.Marshal(outputJSON)
		if mErr != nil {
			return nil, mErr
		}
		outRaw = b
	}
	sr, err := scanStageRun(q.QueryRow(ctx, `
		UPDATE stage_runs
		SET state = $2,
		    ended_at = NOW(),
		    output_text = $3,
		    output_json = $4,
		    error_code = $5,
		    error_message = $6
		WHERE id = $1 AND state IN ('queued','running')
		RETURNING `+stageRunCols,
		id, state, nullableStr(outputText), outRaw, nullableStr(errCode), nullableStr(errMsg),
	))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sr, nil
}

// StageRunCount returns the number of stage_runs recorded for wiID, without
// those that found the engine out of quota.
func (s *PostgresStore) StageRunCount(ctx context.Context, wiID string) (int, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return 0, err
	}
	var count int
	err = q.QueryRow(ctx, `SELECT COUNT(*) FROM stage_runs WHERE work_item_id = $1 AND error_code IS DISTINCT FROM $2`, wiID, ErrProviderQuota).Scan(&count)
	return count, err
}

// AppendEvent inserts a work_item_events row with seq = COALESCE(MAX(seq),0)+1.
// work_item_id is resolved from WithWorkItemID(ctx, id) or ev.Payload["work_item_id"].
func (s *PostgresStore) AppendEvent(ctx context.Context, ev Event) (Event, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return Event{}, err
	}
	wiID := WorkItemIDFromContext(ctx)
	if wiID == "" && ev.Payload != nil {
		if v, ok := ev.Payload["work_item_id"].(string); ok {
			wiID = v
		}
	}
	if wiID == "" {
		return Event{}, fmt.Errorf("%w: work_item_id is required for AppendEvent (use WithWorkItemID or payload)", ErrInvalidRequest)
	}
	payloadJSON, err := marshalJSONObject(ev.Payload)
	if err != nil {
		return Event{}, err
	}
	err = q.QueryRow(ctx, `
		INSERT INTO work_item_events (
			work_item_id, seq, type, actor_type, actor_id, stage_run_id, gate_id, decision_id, payload
		) VALUES (
			$1,
			(SELECT COALESCE(MAX(seq), 0) + 1 FROM work_item_events WHERE work_item_id = $1),
			$2, $3, $4, $5, $6, $7, $8
		)
		RETURNING seq, occurred_at`,
		wiID, ev.Type, ev.ActorType, ev.ActorID,
		nullableStr(ev.StageRunID), nullableStr(ev.GateID), nullableStr(ev.DecisionID), payloadJSON,
	).Scan(&ev.Seq, &ev.OccurredAt)
	if err != nil {
		return Event{}, err
	}
	return ev, nil
}

// ListEvents returns timeline events for wiID with seq > afterSeq ordered by seq ASC.
func (s *PostgresStore) ListEvents(ctx context.Context, wiID string, afterSeq int64, limit int, typ string) ([]Event, int64, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, 0, err
	}
	limit = clampCap(limit, defaultEventCap, maxEventCap)

	var (
		rows pgx.Rows
	)
	if typ != "" {
		rows, err = q.Query(ctx, `
			SELECT seq, type, actor_type, actor_id,
			       COALESCE(stage_run_id, ''), COALESCE(gate_id, ''), COALESCE(decision_id, ''),
			       payload, occurred_at
			FROM work_item_events
			WHERE work_item_id = $1 AND seq > $2 AND type = $3
			ORDER BY seq ASC
			LIMIT $4`, wiID, afterSeq, typ, limit)
	} else {
		rows, err = q.Query(ctx, `
			SELECT seq, type, actor_type, actor_id,
			       COALESCE(stage_run_id, ''), COALESCE(gate_id, ''), COALESCE(decision_id, ''),
			       payload, occurred_at
			FROM work_item_events
			WHERE work_item_id = $1 AND seq > $2
			ORDER BY seq ASC
			LIMIT $3`, wiID, afterSeq, limit)
	}
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var (
		out     = make([]Event, 0)
		lastSeq = afterSeq
	)
	for rows.Next() {
		var (
			ev         Event
			payloadRaw []byte
		)
		if scanErr := rows.Scan(
			&ev.Seq, &ev.Type, &ev.ActorType, &ev.ActorID,
			&ev.StageRunID, &ev.GateID, &ev.DecisionID, &payloadRaw, &ev.OccurredAt,
		); scanErr != nil {
			return nil, 0, scanErr
		}
		if len(payloadRaw) > 0 {
			_ = json.Unmarshal(payloadRaw, &ev.Payload)
		}
		if ev.Payload == nil {
			ev.Payload = map[string]any{}
		}
		if ev.Seq > lastSeq {
			lastSeq = ev.Seq
		}
		out = append(out, ev)
	}
	return out, lastSeq, rows.Err()
}

// AppendMessage inserts a conversation message into work_item_messages.
func (s *PostgresStore) AppendMessage(ctx context.Context, m Message) (Message, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return Message{}, err
	}
	if m.MessageKind == "" {
		m.MessageKind = "chat"
	}
	err = q.QueryRow(ctx, `
		INSERT INTO work_item_messages (
			work_item_id, role, actor_type, actor_id, message_kind, body, ref_kind, ref_id, run_id
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9)
		RETURNING id, created_at`,
		m.WorkItemID, m.Role, m.ActorType, m.ActorID, m.MessageKind, m.Body,
		nullableStr(m.RefKind), nullableStr(m.RefID), nullableStr(m.RunID),
	).Scan(&m.ID, &m.CreatedAt)
	if err != nil {
		return Message{}, err
	}
	return m, nil
}

// ListMessages returns messages for wiID with id > afterID ordered by id ASC.
func (s *PostgresStore) ListMessages(ctx context.Context, wiID string, afterID int64, limit int) ([]Message, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	limit = clampCap(limit, defaultMessageCap, maxMessageCap)
	rows, err := q.Query(ctx, `
		SELECT id, work_item_id, role, actor_type, actor_id, message_kind, body,
		       COALESCE(ref_kind, ''), COALESCE(ref_id, ''), COALESCE(run_id, ''), created_at
		FROM work_item_messages
		WHERE work_item_id = $1 AND id > $2
		ORDER BY id ASC
		LIMIT $3`, wiID, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Message, 0)
	for rows.Next() {
		var m Message
		if scanErr := rows.Scan(
			&m.ID, &m.WorkItemID, &m.Role, &m.ActorType, &m.ActorID, &m.MessageKind,
			&m.Body, &m.RefKind, &m.RefID, &m.RunID, &m.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

const gateDecisionCols = `id, work_item_id, stage_run_id, stage, gate, attempt,
	COALESCE(approval_id, ''), decision, prompt, outputs, COALESCE(when_text, ''),
	COALESCE(evidence_id, ''), opened_by, opened_at, COALESCE(decided_by, ''),
	decided_at, COALESCE(reason, '')`

// CreateGateDecision inserts a new gate_decisions row.
func (s *PostgresStore) CreateGateDecision(ctx context.Context, gd GateDecision) (GateDecision, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return GateDecision{}, err
	}
	if gd.ID == "" {
		id, genErr := NewGateDecisionID()
		if genErr != nil {
			return GateDecision{}, genErr
		}
		gd.ID = id
	}
	if !gateIDRe.MatchString(gd.ID) {
		return GateDecision{}, fmt.Errorf("%w: invalid gate_decision id", ErrInvalidRequest)
	}
	if gd.Attempt <= 0 {
		gd.Attempt = 1
	}
	if gd.Decision == "" {
		gd.Decision = DecisionPending
	}
	err = q.QueryRow(ctx, `
		INSERT INTO gate_decisions (
			id, work_item_id, stage_run_id, stage, gate, attempt, approval_id,
			decision, prompt, outputs, when_text, evidence_id, opened_by
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
		RETURNING opened_at`,
		gd.ID, gd.WorkItemID, gd.StageRunID, gd.Stage, gd.Gate, gd.Attempt,
		nullableStr(gd.ApprovalID), gd.Decision, gd.Prompt, gd.Outputs,
		nullableStr(gd.WhenText), nullableStr(gd.EvidenceID), gd.OpenedBy,
	).Scan(&gd.OpenedAt)
	if err != nil {
		return GateDecision{}, err
	}
	return gd, nil
}

// GetGateDecision loads a gate decision by ID.
func (s *PostgresStore) GetGateDecision(ctx context.Context, id string) (GateDecision, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return GateDecision{}, err
	}
	if !gateIDRe.MatchString(id) {
		return GateDecision{}, ErrNotFound
	}
	return scanGateDecision(q.QueryRow(ctx, `SELECT `+gateDecisionCols+` FROM gate_decisions WHERE id = $1`, id))
}

// LatestGateDecision returns the latest attempt for (stageRunID, gate), or (nil, nil) if none.
func (s *PostgresStore) LatestGateDecision(ctx context.Context, stageRunID, gate string) (*GateDecision, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	gd, err := scanGateDecision(q.QueryRow(ctx, `
		SELECT `+gateDecisionCols+` FROM gate_decisions
		WHERE stage_run_id = $1 AND gate = $2
		ORDER BY attempt DESC
		LIMIT 1`, stageRunID, gate))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &gd, nil
}

// ClaimGateDecision atomically transitions a pending gate decision to a resolved state.
// Returns (nil, nil) if the gate was already decided/cancelled/expired.
func (s *PostgresStore) ClaimGateDecision(ctx context.Context, id, decision, decidedBy, reason string) (*GateDecision, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	gd, err := scanGateDecision(q.QueryRow(ctx, `
		UPDATE gate_decisions
		SET decision = $2,
		    decided_by = $3,
		    decided_at = NOW(),
		    reason = $4
		WHERE id = $1 AND decision = 'pending'
		RETURNING `+gateDecisionCols,
		id, decision, nullableStr(decidedBy), nullableStr(reason),
	))
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &gd, nil
}

// OpenGates returns all currently pending gate decisions for wiID.
func (s *PostgresStore) OpenGates(ctx context.Context, wiID string) ([]GateDecision, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `
		SELECT `+gateDecisionCols+` FROM gate_decisions
		WHERE work_item_id = $1 AND decision = 'pending'
		ORDER BY opened_at ASC, id ASC`, wiID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]GateDecision, 0)
	for rows.Next() {
		gd, scanErr := scanGateDecision(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, gd)
	}
	return out, rows.Err()
}

// CancelPendingGates marks all pending gate decisions for wiID as cancelled and returns their IDs.
func (s *PostgresStore) CancelPendingGates(ctx context.Context, wiID string) ([]string, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	rows, err := q.Query(ctx, `
		UPDATE gate_decisions
		SET decision = 'cancelled',
		    decided_at = NOW()
		WHERE work_item_id = $1 AND decision = 'pending'
		RETURNING id`, wiID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	ids := make([]string, 0)
	for rows.Next() {
		var id string
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// CreateEvidence inserts a decision_evidence row.
func (s *PostgresStore) CreateEvidence(ctx context.Context, e Evidence) (Evidence, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return Evidence{}, err
	}
	if e.ID == "" {
		id, genErr := NewEvidenceID()
		if genErr != nil {
			return Evidence{}, genErr
		}
		e.ID = id
	}
	if !devIDRe.MatchString(e.ID) {
		return Evidence{}, fmt.Errorf("%w: invalid decision_evidence id", ErrInvalidRequest)
	}
	candidates := e.Candidates
	if candidates == nil {
		candidates = []map[string]any{}
	}
	candJSON, err := json.Marshal(candidates)
	if err != nil {
		return Evidence{}, err
	}
	chosenJSON, err := marshalJSONObject(e.Chosen)
	if err != nil {
		return Evidence{}, err
	}
	var eventID any
	if e.EventID > 0 {
		eventID = e.EventID
	}
	err = q.QueryRow(ctx, `
		INSERT INTO decision_evidence (
			id, work_item_id, event_id, kind, method, stage, candidates, chosen,
			rationale, confidence, inputs_sha256, judge_run_id, worker, model
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING created_at`,
		e.ID, e.WorkItemID, eventID, e.Kind, e.Method, nullableStr(e.Stage),
		candJSON, chosenJSON, e.Rationale, e.Confidence, e.InputsSHA256,
		nullableStr(e.JudgeRunID), nullableStr(e.Worker), nullableStr(e.Model),
	).Scan(&e.CreatedAt)
	if err != nil {
		return Evidence{}, err
	}
	e.Candidates = candidates
	return e, nil
}

// GetEvidence loads a decision_evidence row by ID.
func (s *PostgresStore) GetEvidence(ctx context.Context, id string) (Evidence, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return Evidence{}, err
	}
	if !devIDRe.MatchString(id) {
		return Evidence{}, ErrNotFound
	}
	var (
		e         Evidence
		eventID   *int64
		candRaw   []byte
		chosenRaw []byte
	)
	err = q.QueryRow(ctx, `
		SELECT id, work_item_id, event_id, kind, method, COALESCE(stage, ''),
		       candidates, chosen, rationale, confidence, inputs_sha256,
		       COALESCE(judge_run_id, ''), COALESCE(worker, ''), COALESCE(model, ''), created_at
		FROM decision_evidence
		WHERE id = $1`, id).Scan(
		&e.ID, &e.WorkItemID, &eventID, &e.Kind, &e.Method, &e.Stage,
		&candRaw, &chosenRaw, &e.Rationale, &e.Confidence, &e.InputsSHA256,
		&e.JudgeRunID, &e.Worker, &e.Model, &e.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Evidence{}, ErrNotFound
	}
	if err != nil {
		return Evidence{}, err
	}
	if eventID != nil {
		e.EventID = *eventID
	}
	if len(candRaw) > 0 {
		_ = json.Unmarshal(candRaw, &e.Candidates)
	}
	if e.Candidates == nil {
		e.Candidates = []map[string]any{}
	}
	if len(chosenRaw) > 0 {
		_ = json.Unmarshal(chosenRaw, &e.Chosen)
	}
	if e.Chosen == nil {
		e.Chosen = map[string]any{}
	}
	return e, nil
}

// TickCandidates selects active work items (queued/running/awaiting_gate)
// using FOR NO KEY UPDATE SKIP LOCKED in batches (default 50).
// Blocked/awaiting_human items wait for external human input and need no tick,
// nor do items that wait for an engine until their next look: they would take the
// places in the batch of those that can go on.
//
// Each call goes on after the previous batch and starts over at the end. The
// items that wait longest, such as those at a gate, would else fill every batch.
func (s *PostgresStore) TickCandidates(ctx context.Context, limit int) ([]WorkItem, error) {
	q, err := s.runner(ctx)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = defaultTickBatch
	}
	s.tickMu.Lock()
	defer s.tickMu.Unlock()
	after := s.tickAfter
	out, err := tickBatch(ctx, q, after, limit)
	if err == nil && len(out) < limit && after != "" {
		var more []WorkItem
		more, err = tickBatch(ctx, q, "", limit-len(out))
		for _, wi := range more {
			if wi.ID <= after {
				out = append(out, wi)
			}
		}
	}
	if err != nil {
		return nil, err
	}
	s.tickAfter = ""
	if len(out) == limit {
		s.tickAfter = out[limit-1].ID
	}
	return out, nil
}

func tickBatch(ctx context.Context, q queryRunner, after string, limit int) ([]WorkItem, error) {
	rows, err := q.Query(ctx, `
		SELECT `+workItemCols+`
		FROM work_items
		WHERE state IN ('queued','running','awaiting_gate') AND id > $2
		  AND COALESCE((result->'pending'->>'next_look')::timestamptz <= NOW(), TRUE)
		ORDER BY id
		LIMIT $1
		FOR NO KEY UPDATE SKIP LOCKED`, limit, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]WorkItem, 0, limit)
	for rows.Next() {
		wi, scanErr := scanWorkItem(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, wi)
	}
	return out, rows.Err()
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanWorkItem(row rowScanner) (WorkItem, error) {
	var (
		wi        WorkItem
		srcRaw    []byte
		scopeRaw  []byte
		resultRaw []byte
	)
	err := row.Scan(
		&wi.ID, &wi.FactoryID, &wi.WorkspaceID, &wi.DefinitionSnapshotID, &wi.Source, &srcRaw,
		&wi.IdempotencyKey, &wi.Title, &wi.Body, &wi.State, &wi.CurrentStage, &scopeRaw,
		&wi.StateVersion, &wi.ActiveStageRunID, &wi.BudgetTaskID, &wi.BudgetLimitTenths,
		&resultRaw, &wi.CreatedBy, &wi.CreatedAt, &wi.UpdatedAt, &wi.TerminalAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkItem{}, ErrNotFound
	}
	if err != nil {
		return WorkItem{}, err
	}
	if len(srcRaw) > 0 {
		_ = json.Unmarshal(srcRaw, &wi.SourceRef)
	}
	if wi.SourceRef == nil {
		wi.SourceRef = map[string]any{}
	}
	if len(scopeRaw) > 0 {
		_ = json.Unmarshal(scopeRaw, &wi.CurrentScope)
	}
	if wi.CurrentScope == nil {
		wi.CurrentScope = []ScopeFrame{}
	}
	if len(resultRaw) > 0 {
		_ = json.Unmarshal(resultRaw, &wi.Result)
	}
	if wi.Result == nil {
		wi.Result = map[string]any{}
	}
	return wi, nil
}

func scanStageRun(row rowScanner) (StageRun, error) {
	var (
		sr     StageRun
		outRaw []byte
	)
	err := row.Scan(
		&sr.ID, &sr.WorkItemID, &sr.Stage, &sr.Kind, &sr.Purpose, &sr.Worker, &sr.SubjectStageRunID, &sr.Branch, &sr.Attempt,
		&sr.RunID, &sr.TaskID, &sr.Lane, &sr.SessionKey, &sr.State, &sr.PromptSHA256,
		&sr.StartedAt, &sr.EndedAt, &outRaw, &sr.OutputText, &sr.ErrorCode, &sr.ErrorMessage,
		&sr.FailureFingerprint, &sr.FailureTail, &sr.BrakeReason, &sr.ContextMode,
		&sr.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return StageRun{}, ErrNotFound
	}
	if err != nil {
		return StageRun{}, err
	}
	if len(outRaw) > 0 {
		_ = json.Unmarshal(outRaw, &sr.OutputJSON)
	}
	return sr, nil
}

func scanGateDecision(row rowScanner) (GateDecision, error) {
	var gd GateDecision
	err := row.Scan(
		&gd.ID, &gd.WorkItemID, &gd.StageRunID, &gd.Stage, &gd.Gate, &gd.Attempt,
		&gd.ApprovalID, &gd.Decision, &gd.Prompt, &gd.Outputs, &gd.WhenText,
		&gd.EvidenceID, &gd.OpenedBy, &gd.OpenedAt, &gd.DecidedBy, &gd.DecidedAt, &gd.Reason,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return GateDecision{}, ErrNotFound
	}
	return gd, err
}

func marshalJSONObject(m map[string]any) ([]byte, error) {
	if m == nil {
		return []byte("{}"), nil
	}
	return json.Marshal(m)
}

func marshalJSONScope(frames []ScopeFrame) ([]byte, error) {
	if frames == nil {
		return []byte("[]"), nil
	}
	return json.Marshal(frames)
}

func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func clampCap(n, def, max int) int {
	if n <= 0 {
		return def
	}
	if n > max {
		return max
	}
	return n
}

func encodeWorkItemCursor(ts time.Time, id string) string {
	return fmt.Sprintf("%d,%s", ts.UTC().UnixNano(), id)
}

func decodeWorkItemCursor(cursor string) (time.Time, string, error) {
	parts := strings.SplitN(cursor, ",", 2)
	if len(parts) != 2 || !wiIDRe.MatchString(parts[1]) {
		return time.Time{}, "", ErrInvalidRequest
	}
	ns, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil {
		return time.Time{}, "", err
	}
	return time.Unix(0, ns).UTC(), parts[1], nil
}
