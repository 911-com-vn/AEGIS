package worker

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store sentinel errors.
var (
	ErrNotFound     = errors.New("worker_store_not_found")
	ErrInvalidInput = errors.New("worker_store_invalid_input")
)

const crockfordULIDAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var (
	wsnapIDRe    = regexp.MustCompile(`^wsnap_[0-9A-HJKMNP-TV-Z]{26}$`)
	winvIDRe     = regexp.MustCompile(`^winv_[0-9A-HJKMNP-TV-Z]{26}$`)
	sha64LowerRe = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// PostgresStore implements worker.Store backed by PostgreSQL (pgx/v5).
type PostgresStore struct {
	pool *pgxpool.Pool
}

var _ Store = (*PostgresStore)(nil)

// NewPostgresStore creates a PostgresStore backed by pool.
func NewPostgresStore(pool *pgxpool.Pool) *PostgresStore {
	return &PostgresStore{pool: pool}
}

// NewWorkerSnapshotID generates a ULID-backed snapshot ID ("wsnap_" + 26 Crockford Base32 chars).
func NewWorkerSnapshotID() (string, error) { return newWorkerULID("wsnap_") }

// NewWorkerInvocationID generates a ULID-backed invocation ID ("winv_" + 26 Crockford Base32 chars).
func NewWorkerInvocationID() (string, error) { return newWorkerULID("winv_") }

// IsValidSnapshotID reports whether id matches ^wsnap_[0-9A-HJKMNP-TV-Z]{26}$.
func IsValidSnapshotID(id string) bool { return wsnapIDRe.MatchString(id) }

// IsValidInvocationID reports whether id matches ^winv_[0-9A-HJKMNP-TV-Z]{26}$.
func IsValidInvocationID(id string) bool { return winvIDRe.MatchString(id) }

func newWorkerULID(prefix string) (string, error) {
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
	out[0] = crockfordULIDAlphabet[(raw[0]&224)>>5]
	out[1] = crockfordULIDAlphabet[raw[0]&31]
	out[2] = crockfordULIDAlphabet[(raw[1]&248)>>3]
	out[3] = crockfordULIDAlphabet[((raw[1]&7)<<2)|((raw[2]&192)>>6)]
	out[4] = crockfordULIDAlphabet[(raw[2]&62)>>1]
	out[5] = crockfordULIDAlphabet[((raw[2]&1)<<4)|((raw[3]&240)>>4)]
	out[6] = crockfordULIDAlphabet[((raw[3]&15)<<1)|((raw[4]&128)>>7)]
	out[7] = crockfordULIDAlphabet[(raw[4]&124)>>2]
	out[8] = crockfordULIDAlphabet[((raw[4]&3)<<3)|((raw[5]&224)>>5)]
	out[9] = crockfordULIDAlphabet[raw[5]&31]
	out[10] = crockfordULIDAlphabet[(raw[6]&248)>>3]
	out[11] = crockfordULIDAlphabet[((raw[6]&7)<<2)|((raw[7]&192)>>6)]
	out[12] = crockfordULIDAlphabet[(raw[7]&62)>>1]
	out[13] = crockfordULIDAlphabet[((raw[7]&1)<<4)|((raw[8]&240)>>4)]
	out[14] = crockfordULIDAlphabet[((raw[8]&15)<<1)|((raw[9]&128)>>7)]
	out[15] = crockfordULIDAlphabet[(raw[9]&124)>>2]
	out[16] = crockfordULIDAlphabet[((raw[9]&3)<<3)|((raw[10]&224)>>5)]
	out[17] = crockfordULIDAlphabet[raw[10]&31]
	out[18] = crockfordULIDAlphabet[(raw[11]&248)>>3]
	out[19] = crockfordULIDAlphabet[((raw[11]&7)<<2)|((raw[12]&192)>>6)]
	out[20] = crockfordULIDAlphabet[(raw[12]&62)>>1]
	out[21] = crockfordULIDAlphabet[((raw[12]&1)<<4)|((raw[13]&240)>>4)]
	out[22] = crockfordULIDAlphabet[((raw[13]&15)<<1)|((raw[14]&128)>>7)]
	out[23] = crockfordULIDAlphabet[(raw[14]&124)>>2]
	out[24] = crockfordULIDAlphabet[((raw[14]&3)<<3)|((raw[15]&224)>>5)]
	out[25] = crockfordULIDAlphabet[raw[15]&31]
	return prefix + string(out[:]), nil
}

// SnapshotDigest computes the canonical SHA-256 of a worker snapshot (§4 invariant c):
// sha256(canonical_json({effective, instructions, skills sorted by name})).
func SnapshotDigest(effective EffectiveConfig, instructions string, skills []Skill) (string, error) {
	sorted := make([]Skill, len(skills))
	copy(sorted, skills)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].Name != sorted[j].Name {
			return sorted[i].Name < sorted[j].Name
		}
		return sorted[i].Scope < sorted[j].Scope
	})
	payload := struct {
		Effective    EffectiveConfig `json:"effective"`
		Instructions string          `json:"instructions"`
		Skills       []Skill         `json:"skills"`
	}{
		Effective:    effective,
		Instructions: instructions,
		Skills:       sorted,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("marshal snapshot digest payload: %w", err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

const snapshotCols = `id, work_item_id, factory_id, definition_id, worker_name, worker_role,
	engine, COALESCE(model, ''), COALESCE(profile, ''), COALESCE(router, ''),
	snapshot_sha256, effective, instructions, skills, created_at`

// UpsertSnapshot inserts an immutable worker snapshot using ON CONFLICT DO NOTHING.
// If a snapshot already exists for (work_item_id, worker_name), the existing row is returned unchanged.
func (s *PostgresStore) UpsertSnapshot(ctx context.Context, snap WorkerSnapshot) (WorkerSnapshot, error) {
	if s.pool == nil {
		return WorkerSnapshot{}, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if snap.ID == "" {
		id, err := NewWorkerSnapshotID()
		if err != nil {
			return WorkerSnapshot{}, err
		}
		snap.ID = id
	}
	if snap.SnapshotSHA256 == "" {
		digest, err := SnapshotDigest(snap.Effective, snap.Instructions, snap.Skills)
		if err != nil {
			return WorkerSnapshot{}, err
		}
		snap.SnapshotSHA256 = digest
	}
	if err := validateSnapshot(snap); err != nil {
		return WorkerSnapshot{}, err
	}

	effectiveJSON, err := json.Marshal(snap.Effective)
	if err != nil {
		return WorkerSnapshot{}, fmt.Errorf("marshal effective: %w", err)
	}
	skills := snap.Skills
	if skills == nil {
		skills = []Skill{}
	}
	skillsJSON, err := json.Marshal(skills)
	if err != nil {
		return WorkerSnapshot{}, fmt.Errorf("marshal skills: %w", err)
	}

	// Ensure work_item belongs to factory_id when inserting.
	var wiFactory string
	err = s.pool.QueryRow(ctx, `SELECT factory_id FROM work_items WHERE id = $1`, snap.WorkItemID).Scan(&wiFactory)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkerSnapshot{}, ErrNotFound
	}
	if err != nil {
		return WorkerSnapshot{}, err
	}
	if wiFactory != snap.FactoryID {
		return WorkerSnapshot{}, fmt.Errorf("%w: work_item factory_id mismatch", ErrInvalidInput)
	}

	row := s.pool.QueryRow(ctx, `
		INSERT INTO worker_snapshots (
			id, work_item_id, factory_id, definition_id, worker_name, worker_role,
			engine, model, profile, router, snapshot_sha256, effective, instructions, skills
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		ON CONFLICT (work_item_id, worker_name) DO NOTHING
		RETURNING `+snapshotCols,
		snap.ID, snap.WorkItemID, snap.FactoryID, snap.DefinitionID, snap.WorkerName, snap.WorkerRole,
		snap.Engine, nullableStr(snap.Model), nullableStr(snap.Profile), nullableStr(snap.Router),
		snap.SnapshotSHA256, effectiveJSON, snap.Instructions, skillsJSON,
	)
	created, err := scanSnapshot(row)
	if err == nil {
		return created, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return WorkerSnapshot{}, err
	}
	// Already exists: return immutable persisted row.
	return s.GetSnapshot(ctx, snap.WorkItemID, snap.WorkerName)
}

// GetSnapshot loads the immutable snapshot for (workItemID, workerName).
func (s *PostgresStore) GetSnapshot(ctx context.Context, workItemID, workerName string) (WorkerSnapshot, error) {
	if s.pool == nil {
		return WorkerSnapshot{}, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if strings.TrimSpace(workItemID) == "" || strings.TrimSpace(workerName) == "" {
		return WorkerSnapshot{}, ErrNotFound
	}
	return scanSnapshot(s.pool.QueryRow(ctx, `
		SELECT `+snapshotCols+` FROM worker_snapshots
		WHERE work_item_id = $1 AND worker_name = $2`, workItemID, workerName))
}

// ListSnapshots returns all immutable worker snapshots for workItemID ordered by worker_name ASC.
func (s *PostgresStore) ListSnapshots(ctx context.Context, workItemID string) ([]WorkerSnapshot, error) {
	if s.pool == nil {
		return nil, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT `+snapshotCols+` FROM worker_snapshots
		WHERE work_item_id = $1
		ORDER BY worker_name ASC`, workItemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]WorkerSnapshot, 0)
	for rows.Next() {
		sn, scanErr := scanSnapshot(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, sn)
	}
	return out, rows.Err()
}

const invocationCols = `id, work_item_id, COALESCE(stage_run_id, ''), worker_snapshot_id,
	worker_name, COALESCE(stage, ''), attempt, run_id, task_id, state, engine,
	COALESCE(model, ''), COALESCE(reasoning_level, ''), COALESCE(profile, ''),
	isolation, COALESCE(workload_jti, ''), COALESCE(router, ''), router_decision,
	prompt_sha256, prompt_tokens_est, skill_names, COALESCE(budget_cap_tenths, 0),
	COALESCE(error_code, ''), COALESCE(error, ''), started_at, finished_at, created_at`

// CreateInvocation inserts a worker_invocations row.
// Fields run_id, worker_snapshot_id, engine, model, and prompt_sha256 are immutable after insert.
func (s *PostgresStore) CreateInvocation(ctx context.Context, inv WorkerInvocation) (WorkerInvocation, error) {
	if s.pool == nil {
		return WorkerInvocation{}, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if inv.ID == "" {
		id, err := NewWorkerInvocationID()
		if err != nil {
			return WorkerInvocation{}, err
		}
		inv.ID = id
	}
	if inv.State == "" {
		inv.State = "queued"
	}
	if inv.Isolation == "" {
		inv.Isolation = IsolationContainer
	}
	if inv.Attempt <= 0 {
		inv.Attempt = 1
	}
	if inv.SkillNames == nil {
		inv.SkillNames = []string{}
	}
	if err := validateInvocation(inv); err != nil {
		return WorkerInvocation{}, err
	}

	var decisionRaw any
	if inv.RouterDecision != nil {
		b, err := json.Marshal(inv.RouterDecision)
		if err != nil {
			return WorkerInvocation{}, fmt.Errorf("marshal router_decision: %w", err)
		}
		decisionRaw = b
	}
	var budgetCap any
	if inv.BudgetCapTenths > 0 {
		budgetCap = inv.BudgetCapTenths
	}

	row := s.pool.QueryRow(ctx, `
		INSERT INTO worker_invocations (
			id, work_item_id, stage_run_id, worker_snapshot_id, worker_name, stage, attempt,
			run_id, task_id, state, engine, model, reasoning_level, profile, isolation,
			workload_jti, router, router_decision, prompt_sha256, prompt_tokens_est,
			skill_names, budget_cap_tenths, error_code, error, started_at, finished_at
		) VALUES ($1,$2,(SELECT id FROM stage_runs WHERE id = $3::text),$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23,$24,$25,$26)
		RETURNING `+invocationCols,
		inv.ID, inv.WorkItemID, nullableStr(inv.StageRunID), inv.WorkerSnapshotID, inv.WorkerName,
		nullableStr(inv.Stage), inv.Attempt, inv.RunID, inv.TaskID, inv.State, inv.Engine,
		nullableStr(inv.Model), nullableStr(inv.ReasoningLevel), nullableStr(inv.Profile),
		inv.Isolation, nullableStr(inv.WorkloadJTI), nullableStr(inv.Router), decisionRaw,
		inv.PromptSHA256, inv.PromptTokensEst, inv.SkillNames, budgetCap,
		nullableStr(inv.ErrorCode), nullableStr(inv.Error), inv.StartedAt, inv.FinishedAt,
	)
	return scanInvocation(row)
}

// LinkInvocationStageRun attaches stage_run_id to a worker_invocations row
// once the corresponding stage_runs row has been inserted (CreateInvocation
// runs during Prepare before CreateStageRun persists stage_runs).
func (s *PostgresStore) LinkInvocationStageRun(ctx context.Context, runID, stageRunID string) error {
	if s.pool == nil || strings.TrimSpace(runID) == "" || strings.TrimSpace(stageRunID) == "" {
		return nil
	}
	_, err := s.pool.Exec(ctx, `
		UPDATE worker_invocations
		SET stage_run_id = $2
		WHERE run_id = $1 AND stage_run_id IS NULL`,
		runID, stageRunID,
	)
	return err
}

// GetInvocation loads a worker invocation by its unique run_id.
func (s *PostgresStore) GetInvocation(ctx context.Context, runID string) (WorkerInvocation, error) {
	if s.pool == nil {
		return WorkerInvocation{}, fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if strings.TrimSpace(runID) == "" {
		return WorkerInvocation{}, ErrNotFound
	}
	return scanInvocation(s.pool.QueryRow(ctx, `
		SELECT `+invocationCols+` FROM worker_invocations WHERE run_id = $1`, runID))
}

// MarkInvocation updates only mutable runtime columns (state, error_code, error, started_at, finished_at).
// Immutable columns (run_id, worker_snapshot_id, engine, model, prompt_sha256) are never touched.
func (s *PostgresStore) MarkInvocation(ctx context.Context, runID, state, errCode, errMsg string) error {
	if s.pool == nil {
		return fmt.Errorf("%w: database pool is nil", ErrInvalidInput)
	}
	if strings.TrimSpace(runID) == "" {
		return ErrNotFound
	}
	if !isValidInvocationState(state) {
		return fmt.Errorf("%w: invalid invocation state %q", ErrInvalidInput, state)
	}

	tag, err := s.pool.Exec(ctx, `
		UPDATE worker_invocations
		SET state = $2,
		    error_code = $3,
		    error = $4,
		    started_at = CASE
		        WHEN $2 = 'running' AND started_at IS NULL THEN NOW()
		        ELSE started_at
		    END,
		    finished_at = CASE
		        WHEN $2 IN ('succeeded','failed','cancelled') THEN NOW()
		        ELSE finished_at
		    END
		WHERE run_id = $1`,
		runID, state, nullableStr(errCode), nullableStr(errMsg),
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func validateSnapshot(s WorkerSnapshot) error {
	if !IsValidSnapshotID(s.ID) {
		return fmt.Errorf("%w: invalid worker_snapshot id", ErrInvalidInput)
	}
	if strings.TrimSpace(s.WorkItemID) == "" {
		return fmt.Errorf("%w: work_item_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(s.FactoryID) == "" {
		return fmt.Errorf("%w: factory_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(s.DefinitionID) == "" {
		return fmt.Errorf("%w: definition_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(s.WorkerName) == "" {
		return fmt.Errorf("%w: worker_name is required", ErrInvalidInput)
	}
	if strings.TrimSpace(s.WorkerRole) == "" {
		return fmt.Errorf("%w: worker_role is required", ErrInvalidInput)
	}
	if strings.TrimSpace(s.Engine) == "" {
		return fmt.Errorf("%w: engine is required", ErrInvalidInput)
	}
	if !sha64LowerRe.MatchString(s.SnapshotSHA256) {
		return fmt.Errorf("%w: snapshot_sha256 must be 64 lowercase hex chars", ErrInvalidInput)
	}
	return nil
}

func validateInvocation(inv WorkerInvocation) error {
	if !IsValidInvocationID(inv.ID) {
		return fmt.Errorf("%w: invalid worker_invocation id", ErrInvalidInput)
	}
	if strings.TrimSpace(inv.WorkItemID) == "" {
		return fmt.Errorf("%w: work_item_id is required", ErrInvalidInput)
	}
	if !IsValidSnapshotID(inv.WorkerSnapshotID) {
		return fmt.Errorf("%w: invalid worker_snapshot_id", ErrInvalidInput)
	}
	if strings.TrimSpace(inv.WorkerName) == "" {
		return fmt.Errorf("%w: worker_name is required", ErrInvalidInput)
	}
	if strings.TrimSpace(inv.RunID) == "" {
		return fmt.Errorf("%w: run_id is required", ErrInvalidInput)
	}
	if strings.TrimSpace(inv.TaskID) == "" {
		return fmt.Errorf("%w: task_id is required", ErrInvalidInput)
	}
	if !isValidInvocationState(inv.State) {
		return fmt.Errorf("%w: invalid invocation state %q", ErrInvalidInput, inv.State)
	}
	if strings.TrimSpace(inv.Engine) == "" {
		return fmt.Errorf("%w: engine is required", ErrInvalidInput)
	}
	if !isValidIsolation(inv.Isolation) {
		return fmt.Errorf("%w: invalid isolation tier %q", ErrInvalidInput, inv.Isolation)
	}
	if !sha64LowerRe.MatchString(inv.PromptSHA256) {
		return fmt.Errorf("%w: prompt_sha256 must be 64 lowercase hex chars", ErrInvalidInput)
	}
	if inv.PromptTokensEst < 0 {
		return fmt.Errorf("%w: prompt_tokens_est must be >= 0", ErrInvalidInput)
	}
	return nil
}

func isValidInvocationState(state string) bool {
	switch state {
	case "queued", "running", "succeeded", "failed", "cancelled":
		return true
	default:
		return false
	}
}

func isValidIsolation(iso string) bool {
	switch iso {
	case IsolationContainer, IsolationGVisor, IsolationMicroVM:
		return true
	default:
		return false
	}
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSnapshot(row rowScanner) (WorkerSnapshot, error) {
	var (
		sn        WorkerSnapshot
		effRaw    []byte
		skillsRaw []byte
	)
	err := row.Scan(
		&sn.ID, &sn.WorkItemID, &sn.FactoryID, &sn.DefinitionID, &sn.WorkerName, &sn.WorkerRole,
		&sn.Engine, &sn.Model, &sn.Profile, &sn.Router,
		&sn.SnapshotSHA256, &effRaw, &sn.Instructions, &skillsRaw, &sn.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkerSnapshot{}, ErrNotFound
	}
	if err != nil {
		return WorkerSnapshot{}, err
	}
	if len(effRaw) > 0 {
		if err := json.Unmarshal(effRaw, &sn.Effective); err != nil {
			return WorkerSnapshot{}, fmt.Errorf("unmarshal effective: %w", err)
		}
	}
	if len(skillsRaw) > 0 {
		if err := json.Unmarshal(skillsRaw, &sn.Skills); err != nil {
			return WorkerSnapshot{}, fmt.Errorf("unmarshal skills: %w", err)
		}
	}
	if sn.Skills == nil {
		sn.Skills = []Skill{}
	}
	return sn, nil
}

func scanInvocation(row rowScanner) (WorkerInvocation, error) {
	var (
		inv         WorkerInvocation
		decisionRaw []byte
	)
	err := row.Scan(
		&inv.ID, &inv.WorkItemID, &inv.StageRunID, &inv.WorkerSnapshotID,
		&inv.WorkerName, &inv.Stage, &inv.Attempt, &inv.RunID, &inv.TaskID, &inv.State, &inv.Engine,
		&inv.Model, &inv.ReasoningLevel, &inv.Profile,
		&inv.Isolation, &inv.WorkloadJTI, &inv.Router, &decisionRaw,
		&inv.PromptSHA256, &inv.PromptTokensEst, &inv.SkillNames, &inv.BudgetCapTenths,
		&inv.ErrorCode, &inv.Error, &inv.StartedAt, &inv.FinishedAt, &inv.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkerInvocation{}, ErrNotFound
	}
	if err != nil {
		return WorkerInvocation{}, err
	}
	if len(decisionRaw) > 0 {
		var rd RouterDecision
		if err := json.Unmarshal(decisionRaw, &rd); err != nil {
			return WorkerInvocation{}, fmt.Errorf("unmarshal router_decision: %w", err)
		}
		inv.RouterDecision = &rd
	}
	if inv.SkillNames == nil {
		inv.SkillNames = []string{}
	}
	return inv, nil
}

func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}
