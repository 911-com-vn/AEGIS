package approval

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/capability"

	// pgx stdlib driver, registered for database/sql. Same choice as
	// internal/audit so the gateway needs one driver, not two.
	"github.com/aegis/aegis/internal/pgpoolcfg"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// ErrApprovalNotFound is returned by Get/Update when no row matches. The
// router maps it to 404; a nil Approval plus a nil error would have made a
// missing approval indistinguishable from a zero-valued one.
var ErrApprovalNotFound = errors.New("approval: not found")

// ErrApprovalConflict is returned by Update when the row exists but is no
// longer pending or has already expired (F20-F3 optimistic CAS). Without it
// two concurrent decisions could overwrite each other and an expired approval
// could still be flipped to approved.
var ErrApprovalConflict = errors.New("approval: conflict")

// PostgresApprovalStore is the production router.ApprovalStore.
//
// Before this existed the gateway ran approvalStoreAdapter, a no-op whose own
// comment said it was there "so the F5 deps can be wired without requiring the
// F5.1 PostgreSQL-backed store". The consequence was that the entire approval
// workflow - the capability AEGIS claims as its differentiator - persisted
// nothing: Create returned nil without writing, Update returned nil without
// changing anything, and List always came back empty. A decision a human made
// was acknowledged and then lost.
//
// Schema: db/migrations/0007_approvals.sql (table) and
// db/migrations/0008_drop_immutable_triggers.sql (updated_at + the removal of
// the BEFORE UPDATE triggers that made decision persistence impossible).
type PostgresApprovalStore struct {
	db     *sql.DB
	ownsDB bool
}

// NewPostgresApprovalStoreWithDB wraps an externally managed *sql.DB (such as
// a stdlib adapter over gatewayd's shared pgxpool) without taking ownership.
func NewPostgresApprovalStoreWithDB(db *sql.DB) *PostgresApprovalStore {
	return &PostgresApprovalStore{db: db, ownsDB: false}
}

// NewPostgresApprovalStore opens the pool and verifies it can reach the
// database, so a misconfigured DSN fails at startup rather than at the first
// decision a human tries to make.
func NewPostgresApprovalStore(ctx context.Context, dsn string) (*PostgresApprovalStore, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, fmt.Errorf("approval/pg: open: %w", err)
	}
	pgpoolcfg.ConfigureSQLDB(db, int(pgpoolcfg.DefaultStoreMaxConns))
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("approval/pg: ping: %w", err)
	}
	return &PostgresApprovalStore{db: db, ownsDB: true}, nil
}

// Close releases the pool when owned by this store.
func (s *PostgresApprovalStore) Close() error {
	if !s.ownsDB || s.db == nil {
		return nil
	}
	return s.db.Close()
}

// approvalColumns is shared by Get and List so the two can never drift apart.
const approvalColumns = `approval_id, task_id, run_id, principal_id, workspace_id,
	action, risk_class, payload, state, command_hash, nonce, authority_chain,
	decision_by, decision_at, decision_reason, expires_at, created_at`

// Create persists a new approval request.
//
// Note on risk_class: the table CHECK allows only write.local, write.shared and
// destructive. A "read" approval is intentionally unrepresentable - reading does
// not need a human decision - so a caller that passes RiskRead gets a constraint
// violation from the database rather than a row nothing will ever look at.
func (s *PostgresApprovalStore) Create(ctx context.Context, a capability.Approval) error {
	a.EnsureBinding()
	payload, err := json.Marshal(orEmptyPayload(a.Payload))
	if err != nil {
		return fmt.Errorf("approval/pg: marshal payload: %w", err)
	}
	chainBytes, err := json.Marshal(a.EffectiveAuthorityChain())
	if err != nil {
		return fmt.Errorf("approval/pg: marshal authority_chain: %w", err)
	}
	if len(chainBytes) == 0 || string(chainBytes) == "null" {
		chainBytes = []byte("[]")
	}
	expiresAt := a.ExpiresAt
	if expiresAt.IsZero() {
		return fmt.Errorf("approval/pg: approval %s has no expiry; an approval that never expires is a standing grant", a.ID)
	}
	createdAt := a.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	state := a.State
	if state == "" {
		state = capability.ApprovalPending
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO approvals (approval_id, task_id, run_id, principal_id, workspace_id,
		                       action, risk_class, payload, state, command_hash, nonce,
		                       authority_chain, expires_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
		a.ID, nullIfEmpty(a.TaskID), nullIfEmpty(a.RunID), a.PrincipalID, a.WorkspaceID,
		a.Action, string(a.RiskClass), payload, string(state),
		nullIfEmpty(a.CommandHash), nullIfEmpty(a.Nonce), chainBytes,
		expiresAt, createdAt)
	if err != nil {
		return fmt.Errorf("approval/pg: create %s: %w", a.ID, err)
	}
	return nil
}

// Get returns one approval by id.
func (s *PostgresApprovalStore) Get(ctx context.Context, id string) (capability.Approval, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+approvalColumns+` FROM approvals WHERE approval_id = $1`, id)
	a, err := scanApproval(row)
	if errors.Is(err, sql.ErrNoRows) {
		return capability.Approval{}, ErrApprovalNotFound
	}
	if err != nil {
		return capability.Approval{}, fmt.Errorf("approval/pg: get %s: %w", id, err)
	}
	return a, nil
}

// List returns approvals filtered by state and/or workspace. An empty state or
// workspace means "no filter".
//
// Bounded on purpose: the pending queue is scanned by the escalation worker, and
// an unbounded read would grow with the table. 500 is far above any realistic
// pending queue and keeps a pathological table from exhausting memory.
func (s *PostgresApprovalStore) List(ctx context.Context, state capability.ApprovalState, workspace string) ([]capability.Approval, error) {
	q := `SELECT ` + approvalColumns + ` FROM approvals WHERE 1=1`
	args := []any{}
	if state != "" {
		args = append(args, string(state))
		q += fmt.Sprintf(" AND state = $%d", len(args))
	}
	if workspace != "" {
		args = append(args, workspace)
		q += fmt.Sprintf(" AND workspace_id = $%d", len(args))
	}
	q += " ORDER BY created_at DESC LIMIT 500"

	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("approval/pg: list: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]capability.Approval, 0, 16)
	for rows.Next() {
		a, err := scanApproval(rows)
		if err != nil {
			return nil, fmt.Errorf("approval/pg: scan: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("approval/pg: rows: %w", err)
	}
	return out, nil
}

// Update persists a state transition.
//
// A missing row is an error, not a silent success. The no-op adapter returned
// nil here, so a decision against an approval that had been deleted or never
// written looked like it worked.
func (s *PostgresApprovalStore) Update(ctx context.Context, a capability.Approval) error {
	return s.updateCAS(ctx, a, nil)
}

// UpdateWithHook performs the pending-only CAS transition and invokes hook
// inside the same database transaction (F20-F3). If hook returns an error the
// transaction is rolled back, so the approval stays pending instead of being
// approved while the bound proposal was never updated.
func (s *PostgresApprovalStore) UpdateWithHook(ctx context.Context, a capability.Approval, hook func(context.Context) error) error {
	return s.updateCAS(ctx, a, hook)
}

func (s *PostgresApprovalStore) updateCAS(ctx context.Context, a capability.Approval, hook func(context.Context) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("approval/pg: begin update %s: %w", a.ID, err)
	}
	defer func() { _ = tx.Rollback() }()
	// Transitioning pending -> expired specifically happens once expires_at has
	// elapsed (e.g. EscalationWorker T+24h auto-deny on a 24h-TTL approval).
	// All other transitions (approved, denied) require expires_at > now() so an
	// expired approval can never be approved (F20-F3).
	query := `
		UPDATE approvals
		   SET state = $2, decision_by = $3, decision_at = $4, decision_reason = $5,
		       updated_at = now()
		 WHERE approval_id = $1
		   AND state = 'pending'
		   AND (expires_at IS NULL OR expires_at > now())`
	if a.State == capability.ApprovalExpired {
		query = `
		UPDATE approvals
		   SET state = $2, decision_by = $3, decision_at = $4, decision_reason = $5,
		       updated_at = now()
		 WHERE approval_id = $1
		   AND state = 'pending'`
	}
	tag, err := tx.ExecContext(ctx, query,
		a.ID, string(a.State), nullIfEmpty(a.DecisionBy), nullTime(a.DecisionAt), nullIfEmpty(a.DecisionReason))
	if err != nil {
		return fmt.Errorf("approval/pg: update %s: %w", a.ID, err)
	}
	// pgx's stdlib driver returns (int64, error) from RowsAffected, unlike
	// database/sql's own drivers.
	n, raErr := tag.RowsAffected()
	if raErr != nil {
		return fmt.Errorf("approval/pg: update %s: rows affected: %w", a.ID, raErr)
	}
	if n == 0 {
		var exists bool
		if qerr := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM approvals WHERE approval_id = $1)`, a.ID).Scan(&exists); qerr != nil {
			return fmt.Errorf("approval/pg: update %s: %w", a.ID, qerr)
		}
		if !exists {
			return ErrApprovalNotFound
		}
		return ErrApprovalConflict
	}
	if hook != nil {
		if herr := hook(ctx); herr != nil {
			return herr
		}
	}
	if cerr := tx.Commit(); cerr != nil {
		return fmt.Errorf("approval/pg: commit update %s: %w", a.ID, cerr)
	}
	return nil
}

// Consume uses up an approved, unexpired approval. Exactly one caller succeeds;
// every other one gets ErrApprovalConflict.
func (s *PostgresApprovalStore) Consume(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE approvals SET consumed_at = now(), updated_at = now()
		 WHERE approval_id = $1 AND state = 'approved' AND consumed_at IS NULL AND expires_at > now()`, id)
	if err != nil {
		return fmt.Errorf("approval/pg: consume %s: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("approval/pg: consume %s: %w", id, err)
	} else if n != 1 {
		return ErrApprovalConflict
	}
	return nil
}

// PendingIDs lists the approvals the escalation worker still has to advance.
// Ordering is oldest-first so the worker drains the queue in the order humans
// are waiting on it.
func (s *PostgresApprovalStore) PendingIDs(ctx context.Context) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT approval_id FROM approvals WHERE state = $1 ORDER BY created_at ASC`,
		string(capability.ApprovalPending))
	if err != nil {
		return nil, fmt.Errorf("approval/pg: pending: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("approval/pg: pending scan: %w", err)
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// scanRow is the subset of *sql.Row and *sql.Rows that scanApproval needs, so
// one scanner serves both Get and List.
type scanRow interface {
	Scan(dest ...any) error
}

func scanApproval(r scanRow) (capability.Approval, error) {
	var (
		a           capability.Approval
		taskID      sql.NullString
		runID       sql.NullString
		rc          string
		payload     []byte
		state       string
		commandHash sql.NullString
		nonce       sql.NullString
		chainBytes  []byte
		decisionBy  sql.NullString
		decisionAt  sql.NullTime
		reason      sql.NullString
	)
	err := r.Scan(&a.ID, &taskID, &runID, &a.PrincipalID, &a.WorkspaceID,
		&a.Action, &rc, &payload, &state, &commandHash, &nonce, &chainBytes,
		&decisionBy, &decisionAt, &reason, &a.ExpiresAt, &a.CreatedAt)
	if err != nil {
		return capability.Approval{}, err
	}
	a.TaskID = taskID.String
	a.RunID = runID.String
	a.RiskClass = capability.RiskClass(rc)
	a.State = capability.ApprovalState(state)
	a.CommandHash = commandHash.String
	a.Nonce = nonce.String
	a.DecisionBy = decisionBy.String
	a.DecisionReason = reason.String
	if decisionAt.Valid {
		a.DecisionAt = decisionAt.Time
	}
	if len(chainBytes) > 0 {
		var chain []string
		if err := json.Unmarshal(chainBytes, &chain); err == nil {
			a.AuthorityChain = chain
		}
	}
	if len(payload) > 0 {
		m := map[string]any{}
		if err := json.Unmarshal(payload, &m); err != nil {
			return capability.Approval{}, fmt.Errorf("unmarshal payload: %w", err)
		}
		a.Payload = m
	}
	if a.CommandHash == "" {
		a.CommandHash = capability.ComputeCommandHash(a)
	}
	if len(a.AuthorityChain) == 0 && a.PrincipalID != "" {
		a.AuthorityChain = []string{a.PrincipalID}
	}
	return a, nil
}

func orEmptyPayload(m map[string]any) map[string]any {
	if m == nil {
		return map[string]any{}
	}
	return m
}

// nullIfEmpty writes NULL rather than an empty string, so `run_id IS NOT NULL`
// stays a meaningful query.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullTime(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t
}
