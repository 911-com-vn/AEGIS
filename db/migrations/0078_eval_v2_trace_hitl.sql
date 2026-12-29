-- 0078_eval_v2_trace_hitl.sql — Dify Wave D4 (DF-20, DF-21, DF-23, up-only, R7).

BEGIN;

-- DF-20: 4-rubric reference-free Agent Judge metadata on scorer_results.
ALTER TABLE scorer_results
    ADD COLUMN IF NOT EXISTS rubric_mode TEXT NOT NULL DEFAULT 'classification'
        CHECK (rubric_mode IN ('classification', 'agent_4rubric')),
    ADD COLUMN IF NOT EXISTS criteria_scores JSONB NOT NULL DEFAULT '{}'::jsonb;

-- DF-21: Provider-neutral canonical trace delivery outbox with uncertain state.
CREATE TABLE IF NOT EXISTS trace_deliveries (
    id              TEXT PRIMARY KEY,
    trace_id        TEXT NOT NULL,
    provider        TEXT NOT NULL,
    payload_rev     INT NOT NULL DEFAULT 1,
    status          TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'exporting', 'acked', 'failed', 'uncertain')),
    lease_until     TIMESTAMPTZ,
    attempts        INT NOT NULL DEFAULT 0,
    last_error      TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS trace_deliveries_pending_idx
    ON trace_deliveries (status, lease_until, created_at)
    WHERE status IN ('pending', 'exporting');

-- DF-23: Multi-channel structured HITL forms (console | web | email | im).
CREATE TABLE IF NOT EXISTS human_input_forms (
    id              TEXT PRIMARY KEY,
    workspace_id    TEXT NOT NULL,
    approval_id     TEXT,
    channel         TEXT NOT NULL CHECK (channel IN ('console', 'web', 'email', 'im')),
    provider        TEXT NOT NULL DEFAULT 'console',
    form_schema     JSONB NOT NULL DEFAULT '{}'::jsonb,
    response_data   JSONB,
    status          TEXT NOT NULL DEFAULT 'pending'
        CHECK (status IN ('pending', 'submitted', 'expired', 'cancelled')),
    expires_at      TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS human_input_forms_ws_status_idx
    ON human_input_forms (workspace_id, status, created_at DESC);

-- DF-23: Pure-planner IM directory reconciliation audit runs.
CREATE TABLE IF NOT EXISTS im_directory_sync_runs (
    id              TEXT PRIMARY KEY,
    workspace_id    TEXT NOT NULL,
    provider        TEXT NOT NULL,
    plan_summary    JSONB NOT NULL DEFAULT '{}'::jsonb,
    blocked_codes   JSONB NOT NULL DEFAULT '[]'::jsonb,
    applied_count   INT NOT NULL DEFAULT 0,
    status          TEXT NOT NULL CHECK (status IN ('planned', 'blocked', 'applied', 'failed')),
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

COMMIT;
