-- 0059_factory_loop_brakes_risk_gate.sql
-- Wave 1: Hard Loop Brakes (Same-Failure-Twice fingerprint + compressed tail)
-- and Tamper-Proof Risk Sorter audit/shadow-mode persistence.

ALTER TABLE work_item_stage_runs
    ADD COLUMN IF NOT EXISTS failure_fingerprint TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS failure_tail        TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS brake_reason        TEXT NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS idx_stage_runs_failure_fp
    ON work_item_stage_runs (work_item_id, stage, failure_fingerprint)
    WHERE failure_fingerprint <> '';

CREATE TABLE IF NOT EXISTS factory_risk_assessments (
    id                 TEXT        PRIMARY KEY,
    workspace_id       TEXT        NOT NULL,
    factory_id         TEXT        NOT NULL DEFAULT '',
    work_item_id       TEXT        NOT NULL DEFAULT '',
    stage_run_id       TEXT        NOT NULL DEFAULT '',
    pr_number          INTEGER     NOT NULL DEFAULT 0,
    repo               TEXT        NOT NULL DEFAULT '',
    risk_level         TEXT        NOT NULL CHECK (risk_level IN ('low', 'medium', 'high')),
    shadow_mode        BOOLEAN     NOT NULL DEFAULT TRUE,
    total_lines        INTEGER     NOT NULL DEFAULT 0,
    added_lines        INTEGER     NOT NULL DEFAULT 0,
    deleted_lines      INTEGER     NOT NULL DEFAULT 0,
    deleted_test_lines INTEGER     NOT NULL DEFAULT 0,
    reasons_json       JSONB       NOT NULL DEFAULT '[]'::jsonb,
    evaluated_from_sha TEXT        NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_factory_risk_assessments_ws_wi
    ON factory_risk_assessments (workspace_id, work_item_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_factory_risk_assessments_level
    ON factory_risk_assessments (workspace_id, risk_level, created_at DESC);
