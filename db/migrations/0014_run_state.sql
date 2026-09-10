-- I4: durable run state, so the task tree survives a gateway restart.
--
-- Budgets already live in Postgres (0012, 0013), and so do approvals and the
-- audit ledger, but run state was an in-process map. The asymmetry was the
-- dangerous kind: after a restart the gateway still enforced every ceiling
-- correctly while having lost all memory of WHICH run spent the money. An
-- operator reading GET /api/v1/tasks/:id would see spent_tenths climbing
-- against an empty run list - a ledger with no counterparties.
--
-- Written by the gateway as it consumes run events. Read by GET /runs/:id and
-- GET /api/v1/tasks/:id.
--
-- Write volume matters here. The NATS consumer sees an event per stdout line,
-- so the store de-duplicates in process and writes only when the RESOLVED
-- record actually changes (QUEUED -> RUNNING -> terminal). Without that, a
-- chatty run would issue one UPDATE per line of output.

CREATE TABLE IF NOT EXISTS run_state (
    run_id       TEXT PRIMARY KEY,
    task_id      TEXT,
    workspace_id TEXT,
    status       TEXT NOT NULL,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- Names the statuses the Go code can write. A new status must come with a
    -- migration rather than appearing silently in production.
    CONSTRAINT run_state_status_known CHECK (
        status IN ('QUEUED','RUNNING','COMPLETED','FAILED','CANCELLED','ORPHANED')
    )
);

-- GET /api/v1/tasks/:id lists a task oldest-first; this index serves both the
-- filter and the ordering.
CREATE INDEX IF NOT EXISTS run_state_task_idx
    ON run_state (task_id, updated_at);

-- Operator scans of recently-active runs in a workspace.
CREATE INDEX IF NOT EXISTS run_state_workspace_idx
    ON run_state (workspace_id, updated_at DESC);
