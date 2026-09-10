-- F6 D8: per-task budget engine — the production TaskBudget schema.
--
-- `internal/budget/postgres.go` has always described this table in a comment
-- and pointed at "migrations/task_budget.sql", a file that never existed. The
-- Postgres backend therefore could not be deployed: NewPostgresTaskBudget would
-- connect fine and every read/write would fail with
-- 'relation "task_budget" does not exist'. The integration test that covers it
-- (TestPostgresTaskBudgetIntegration) is gated on $AEGIS_TEST_PG and so never
-- ran in CI.
--
-- Denomination: spending is in TENTHS OF CENTS
-- (`internal/budget/task_budget.go`: "spending is denominated in
-- tenths-of-cents"). The column names carry the historical `_cents` suffix;
-- they are kept because the Go code reads them by name.
--
-- Concurrency contract: every mutation is a single statement that the server
-- serializes, and the row lock is what makes the limit check sound.
--
--   TryCharge  UPDATE ... SET spent_cents = spent_cents + $2
--              WHERE task_id = $1 AND spent_cents + $2 <= limit_cents
--   SetLimit   INSERT ... ON CONFLICT (task_id) DO UPDATE
--
-- Two concurrent TryCharge calls cannot both pass the check, because the second
-- blocks on the row lock and re-evaluates the WHERE clause against the
-- committed value.
--
-- Deliberately NO `CHECK (spent_cents <= limit_cents)`.
--   SetLimit can legitimately lower a limit below what is already spent, and a
--   cross-column CHECK would reject that. Worse, SetLimit discards its error
--   (`_, _ = p.pool.Exec(...)`), so the rejection would be a SILENT no-op: the
--   operator would believe the new limit applied. The invariant is instead
--   enforced where it matters — the WHERE clause above — and an over-limit task
--   simply cannot charge further, which is the safe direction.

CREATE TABLE IF NOT EXISTS task_budget (
    task_id     TEXT        PRIMARY KEY,
    limit_cents BIGINT      NOT NULL CHECK (limit_cents >= 0),
    spent_cents BIGINT      NOT NULL DEFAULT 0 CHECK (spent_cents >= 0),
    updated_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- The admin console Watch panel reads Spent()/Limit() per task; the primary key
-- already serves those point lookups. An index on updated_at is added for
-- operator scans of recently-active budgets, which is the only other access
-- pattern the F6 spec names.
CREATE INDEX IF NOT EXISTS task_budget_updated_at_idx
    ON task_budget (updated_at DESC);
