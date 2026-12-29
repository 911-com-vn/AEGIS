package budget

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/aegis/aegis/internal/pgpoolcfg"
	"github.com/jackc/pgx/v5"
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
	pool     *pgxpool.Pool
	ownsPool bool
}

// NewPostgresTaskBudgetWithPool wraps an externally managed shared pool.
func NewPostgresTaskBudgetWithPool(pool *pgxpool.Pool) *PostgresTaskBudget {
	return &PostgresTaskBudget{pool: pool, ownsPool: false}
}

// NewPostgresTaskBudget connects with a bounded pgx pool. Caller is
// responsible for closing the pool via the embed lifecycle.
func NewPostgresTaskBudget(ctx context.Context, dsn string) (*PostgresTaskBudget, error) {
	pool, err := pgpoolcfg.NewPool(ctx, dsn, pgpoolcfg.DefaultStoreMaxConns, "AEGIS_PG_STORE_MAX_CONNS")
	if err != nil {
		return nil, fmt.Errorf("budget/pg: %w", err)
	}
	return &PostgresTaskBudget{pool: pool, ownsPool: true}, nil
}

// Close releases the underlying pgx connection pool when owned.
func (p *PostgresTaskBudget) Close() {
	if p.ownsPool && p.pool != nil {
		p.pool.Close()
	}
}

func (p *PostgresTaskBudget) SetLimit(taskID string, limit int) {
	// First-writer-wins: never overwrite an existing budget ceiling (F18-F5).
	_, _ = p.pool.Exec(context.Background(),
		`INSERT INTO task_budget (task_id, limit_cents, spent_cents)
		 VALUES ($1, $2, 0)
		 ON CONFLICT (task_id) DO NOTHING`,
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

// chargedFor is longer than any run event can come again.
const chargedFor = 30 * 24 * time.Hour

// ChargeRun implements RunCharger. The mark that the run was charged is written
// together with the charge.
func (p *PostgresTaskBudget) ChargeRun(ctx context.Context, runID, taskID string, model int, runtime time.Duration, runtimeCharge int) error {
	if model <= 0 && runtimeCharge <= 0 {
		return nil
	}
	var refused error
	err := pgx.BeginFunc(ctx, p.pool, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO shared_claims (key, expires_at) VALUES ('charge:' || $1, now() + $2::interval)
			ON CONFLICT (key) DO NOTHING`, runID, chargedFor)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		charge := func(what string, amount int, ms int64, runtimeShare int) error {
			if amount <= 0 {
				return nil
			}
			tag, err := tx.Exec(ctx, `UPDATE task_budget SET spent_cents = spent_cents + $2, runtime_ms = runtime_ms + $3,
				       runtime_charge_cents = runtime_charge_cents + $4, updated_at = now()
				 WHERE task_id = $1 AND spent_cents + $2 <= limit_cents`, taskID, min(amount, maxCharge), ms, runtimeShare)
			if err == nil && tag.RowsAffected() == 0 {
				refused = errors.Join(refused, fmt.Errorf("%s charge of %d tenths refused: %w", what, amount, ErrBudgetExceeded))
			}
			return err
		}
		if err := charge("model", model, 0, 0); err != nil {
			return err
		}
		return charge("runtime", runtimeCharge, runtime.Milliseconds(), runtimeCharge)
	})
	return errors.Join(err, refused)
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

// AddRuntime accumulates the runtime component for a task.
//
// It does NOT touch spent_cents: ChargeRuntime already charged the money
// through TryCharge. runtime_charge_cents is a SUBSET of spent_cents recorded
// so the console can show how much of the spend was time rather than tokens.
// Adding it to spent_cents here would double-charge the task.
//
// Schema: db/migrations/0013_budget_runtime.sql.
func (p *PostgresTaskBudget) AddRuntime(ctx context.Context, taskID string, d time.Duration, tenths int) error {
	var ms int64
	if d > 0 {
		ms = d.Milliseconds()
	}
	if tenths < 0 {
		tenths = 0
	}
	_, err := p.pool.Exec(ctx,
		`UPDATE task_budget
		    SET runtime_ms = runtime_ms + $2,
		        runtime_charge_cents = runtime_charge_cents + $3,
		        updated_at = now()
		  WHERE task_id = $1`, taskID, ms, tenths)
	return err
}

// RuntimeTotals returns the accumulated runtime milliseconds and the runtime
// share of the spend. A missing row reads as (0, 0).
func (p *PostgresTaskBudget) RuntimeTotals(taskID string) (int64, int) {
	var ms int64
	var tenths int
	_ = p.pool.QueryRow(context.Background(),
		`SELECT runtime_ms, runtime_charge_cents FROM task_budget WHERE task_id = $1`,
		taskID).Scan(&ms, &tenths)
	return ms, tenths
}
