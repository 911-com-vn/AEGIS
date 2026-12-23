-- F17/F19/F20 Spec Delta Queue (2026-12-23.2): additive deltas from Zite review.
-- Up-only, ONE transaction (run.sh --single-transaction). R7: never edit shipped
-- migrations 0005-0021; every statement here is additive (CREATE TABLE IF NOT
-- EXISTS / ADD COLUMN IF NOT EXISTS) with no DROP and no modification of old columns.

BEGIN;

-- F17-Δ1: lightweight outbound Egress Broker call trace (F17 §8.2.1 #5).
-- Deliberately NO secret, request/response body, URL query or headers column.
CREATE TABLE IF NOT EXISTS broker_call_traces (
    id             TEXT PRIMARY KEY,                    -- btr_<ULID>
    workspace_id   TEXT NOT NULL,
    run_id         TEXT NOT NULL,
    stage_run_id   TEXT,
    target_host    TEXT NOT NULL,                       -- host[:port] only, never credentials/URL
    method         TEXT NOT NULL,                       -- HTTP method or MCP/LLM verb
    status_code    INT NOT NULL DEFAULT 0,
    duration_ms    INT NOT NULL DEFAULT 0 CHECK (duration_ms >= 0),
    blocked        BOOLEAN NOT NULL DEFAULT FALSE,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS broker_call_traces_run_idx
    ON broker_call_traces (workspace_id, run_id, created_at, id);
CREATE INDEX IF NOT EXISTS broker_call_traces_stage_idx
    ON broker_call_traces (stage_run_id, created_at) WHERE stage_run_id IS NOT NULL;

-- F19-Δ1/D19.11: skip reasons, test-run flag and paused connection state.
ALTER TABLE automations
    ADD COLUMN IF NOT EXISTS skip_reason        TEXT,
    ADD COLUMN IF NOT EXISTS is_test            BOOLEAN NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS paused_connection  BOOLEAN NOT NULL DEFAULT FALSE;

ALTER TABLE integration_deliveries
    ADD COLUMN IF NOT EXISTS skip_reason TEXT,
    ADD COLUMN IF NOT EXISTS is_test     BOOLEAN NOT NULL DEFAULT FALSE;

CREATE INDEX IF NOT EXISTS integration_deliveries_test_idx
    ON integration_deliveries (factory_id, is_test, received_at DESC);

-- F19-Δ1/D19.11: resume_from_stage on work item events (reused stages tagged in payload).
ALTER TABLE work_item_events
    ADD COLUMN IF NOT EXISTS resume_from_stage TEXT;

-- F20-Δ1/F20-D11: shared org/dept spend pool + default per-principal ceiling.
-- Denominated in USD (numeric 12,2); 0 = immediate hard lock on new AI spend
-- while read endpoints stay available. No dead quota reservation: actual spend
-- is read from task_budget (0012) for the rolling month/week period.
CREATE TABLE IF NOT EXISTS spend_pools (
    workspace_id       TEXT PRIMARY KEY,
    dept_id            TEXT NOT NULL DEFAULT '',
    shared_limit_usd   NUMERIC(12,2) NOT NULL DEFAULT 0 CHECK (shared_limit_usd >= 0),
    default_limit_usd  NUMERIC(12,2) NOT NULL DEFAULT 0 CHECK (default_limit_usd >= 0),
    period             TEXT NOT NULL DEFAULT 'month' CHECK (period IN ('month','week')),
    updated_by         TEXT NOT NULL DEFAULT '',
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS principal_spend_limits (
    workspace_id TEXT NOT NULL,
    principal_id TEXT NOT NULL,                          -- usr_* / agt_*
    mode         TEXT NOT NULL DEFAULT 'use_default'
                 CHECK (mode IN ('use_default','unlimited','custom_limit')),
    limit_usd    NUMERIC(12,2) NOT NULL DEFAULT 0 CHECK (limit_usd >= 0),
    updated_by   TEXT NOT NULL DEFAULT '',
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (workspace_id, principal_id)
);
CREATE INDEX IF NOT EXISTS principal_spend_limits_workspace_idx
    ON principal_spend_limits (workspace_id);

-- F20-Δ1: hard-delete artifact purge (GDPR / secret removal), separate from revoke.
ALTER TABLE artifacts
    ADD COLUMN IF NOT EXISTS purged_at TIMESTAMPTZ;
CREATE INDEX IF NOT EXISTS artifacts_purged_idx
    ON artifacts (purged_at) WHERE purged_at IS NOT NULL;

COMMIT;
