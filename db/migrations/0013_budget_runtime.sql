-- I3: runtime component for the per-task budget (arch §10.4).
--
-- Claude Managed Agents prices a session on model tokens, web searches AND
-- wall-clock running time ("Session running time, at $0.08 per hour", public
-- list price). AEGIS priced only tokens, so a run that hung for three hours was
-- free in the ledger while still holding a container, CPU and a node slot.
--
-- These columns split the existing spend into its parts:
--
--   spent_cents           AUTHORITATIVE TOTAL. It is what the limit check in
--                         internal/budget/postgres.go compares against.
--   runtime_charge_cents  the runtime SUBSET of spent_cents.
--
-- A reader must NOT add the two together: runtime_charge_cents is already
-- included in spent_cents. runtime_ms records the raw duration the charge was
-- derived from, so an operator can recompute the charge at a different rate.
--
-- Idempotent on purpose (ADD COLUMN IF NOT EXISTS) so a re-run after a partial
-- rollout is safe. The migration runner records each file by name and sha256 and
-- wraps it in one transaction, so a failure here leaves the table untouched.

ALTER TABLE task_budget
    ADD COLUMN IF NOT EXISTS runtime_ms BIGINT NOT NULL DEFAULT 0;

ALTER TABLE task_budget
    ADD COLUMN IF NOT EXISTS runtime_charge_cents BIGINT NOT NULL DEFAULT 0;

-- Negative values would mean time ran backwards; refuse them at the storage
-- layer rather than trusting every future caller. Added separately from the
-- columns above so the constraint is created even when the column pre-existed.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'task_budget_runtime_nonneg'
    ) THEN
        ALTER TABLE task_budget
            ADD CONSTRAINT task_budget_runtime_nonneg
            CHECK (runtime_ms >= 0 AND runtime_charge_cents >= 0);
    END IF;
END $$;
