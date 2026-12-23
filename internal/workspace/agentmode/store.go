package agentmode

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/workspace"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// MemoryApprovalBroker is the deterministic in-memory F5 approval broker.
type MemoryApprovalBroker struct {
	rows map[string]capability.Approval
	now  func() time.Time
}

func NewMemoryApprovalBroker() *MemoryApprovalBroker {
	return &MemoryApprovalBroker{rows: map[string]capability.Approval{}, now: time.Now}
}

func (b *MemoryApprovalBroker) Create(_ context.Context, a capability.Approval) error {
	if a.ID == "" || a.State == "" {
		return ErrApprovalRequired
	}
	if _, ok := b.rows[a.ID]; ok {
		return errors.New("approval exists")
	}
	if a.CreatedAt.IsZero() && b.now != nil {
		a.CreatedAt = b.now().UTC()
	}
	b.rows[a.ID] = a
	return nil
}

func (b *MemoryApprovalBroker) Get(_ context.Context, id string) (capability.Approval, error) {
	a, ok := b.rows[id]
	if !ok {
		return capability.Approval{}, errors.New("approval_not_found")
	}
	return a, nil
}

// PostgresApprovalBroker persists pending approvals into existing 0007.approvals
// (no migration outside 0023 §4).
type PostgresApprovalBroker struct{ pool *pgxpool.Pool }

func NewPostgresApprovalBroker(pool *pgxpool.Pool) *PostgresApprovalBroker {
	return &PostgresApprovalBroker{pool: pool}
}

func (b *PostgresApprovalBroker) Create(ctx context.Context, a capability.Approval) error {
	payload, err := json.Marshal(a.Payload)
	if err != nil {
		return err
	}
	expires := a.ExpiresAt
	if expires.IsZero() {
		expires = time.Now().UTC().Add(24 * time.Hour)
	}
	_, err = b.pool.Exec(ctx, `INSERT INTO approvals
		(approval_id, task_id, run_id, principal_id, workspace_id, action, risk_class,
		 payload, state, expires_at, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8::jsonb,$9,$10,$11)`,
		a.ID, a.TaskID, a.RunID, a.PrincipalID, a.WorkspaceID, a.Action,
		string(a.RiskClass), payload, string(a.State), expires, a.CreatedAt)
	return err
}

func (b *PostgresApprovalBroker) Get(ctx context.Context, id string) (capability.Approval, error) {
	var a capability.Approval
	var payload []byte
	var state string
	var risk string
	err := b.pool.QueryRow(ctx, `SELECT approval_id, COALESCE(task_id,''), COALESCE(run_id,''),
		principal_id, workspace_id, action, risk_class, payload, state, expires_at, created_at
		FROM approvals WHERE approval_id=$1`, id).Scan(
		&a.ID, &a.TaskID, &a.RunID, &a.PrincipalID, &a.WorkspaceID, &a.Action,
		&risk, &payload, &state, &a.ExpiresAt, &a.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return capability.Approval{}, errors.New("approval_not_found")
	}
	if err != nil {
		return capability.Approval{}, err
	}
	a.RiskClass = capability.RiskClass(risk)
	a.State = capability.ApprovalState(state)
	_ = json.Unmarshal(payload, &a.Payload)
	return a, nil
}

func newApprovalID() (string, error) { return workspace.NewID("apr_") }
