package budget

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// PostgresTaskBudget is the production TaskBudget. Its schema lives in
// db/migrations/0012_task_budget.sql — this comment previously pointed at
// "migrations/task_budget.sql", a file that never existed, so the backend was
// undeployable: the pool connected and every statement then failed with
// 'relation "task_budget" does not exist'.
//
// Spending is updated via a single UPDATE that atomically checks the limit;
// the row-level lock provides concurrency safety. Two concurrent TryCharge
// calls cannot both pass, because the second blocks on the row lock and
// re-evaluates its WHERE clause against the committed value (covered by
// TestPostgresTaskBudgetConcurrentCharges).
type PostgresTaskBudget struct {
	pool *pgxpool.Pool
}

// NewPostgresTaskBudget connects with a pgx pool. Caller is
// responsible for closing the pool via the embed lifecycle.
func NewPostgresTaskBudget(ctx context.Context, dsn string) (*PostgresTaskBudget, error) {
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("budget/pg: %w", err)
	}
	return &PostgresTaskBudget{pool: pool}, nil
}

// Close releases the underlying pgx connection pool.
func (p *PostgresTaskBudget) Close() { p.pool.Close() }

func (p *PostgresTaskBudget) SetLimit(taskID string, limit int) {
	_, _ = p.pool.Exec(context.Background(),
		`INSERT INTO task_budget (task_id, limit_cents, spent_cents)
		 VALUES ($1, $2, 0)
		 ON CONFLICT (task_id) DO UPDATE SET limit_cents = $2, updated_at = now()`,
		taskID, limit)
}

// TryCharge uses an atomic UPDATE … WHERE that includes the limit
// check, so two concurrent callers cannot both pass the check.
func (p *PostgresTaskBudget) TryCharge(ctx context.Context, taskID string, amount int) error {
	if amount < 0 {
		return errors.New("budget: negative charge")
	}
	if amount > maxCharge {
		return errChargeTooLarge
	}
	tag, err := p.pool.Exec(ctx,
		`UPDATE task_budget
		   SET spent_cents = spent_cents + $2, updated_at = now()
		 WHERE task_id = $1
		   AND spent_cents + $2 <= limit_cents`, taskID, amount)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrBudgetExceeded
	}
	return nil
}

func (p *PostgresTaskBudget) Spent(taskID string) int {
	var n int
	_ = p.pool.QueryRow(context.Background(),
		`SELECT spent_cents FROM task_budget WHERE task_id = $1`, taskID).Scan(&n)
	return n
}

func (p *PostgresTaskBudget) Limit(taskID string) int {
	var n int
	_ = p.pool.QueryRow(context.Background(),
		`SELECT limit_cents FROM task_budget WHERE task_id = $1`, taskID).Scan(&n)
	return n
}

// OnWarn is a no-op for the Postgres backend; the F5b Admin Console
// Watch panel reads Spent() / Limit() periodically instead.
func (p *PostgresTaskBudget) OnWarn(_ func(string, int)) {}
