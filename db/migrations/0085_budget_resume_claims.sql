-- 0085_budget_resume_claims.sql — [911-684][M8.1]
-- Single-CTE xmin budget hard-stop support for regular runs (PRD §4.4)
-- and race-free budget_resume_claims table respecting stopped_by_person.

CREATE TABLE IF NOT EXISTS budget_resume_claims (
    id                  TEXT PRIMARY KEY,
    run_id              TEXT NOT NULL,
    enforcement_version BIGINT NOT NULL DEFAULT 1,
    claimed_by          TEXT NOT NULL,
    stopped_by_person   BOOLEAN NOT NULL DEFAULT FALSE,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT uq_budget_resume_claims_run_ver UNIQUE (run_id, enforcement_version)
);

CREATE INDEX IF NOT EXISTS idx_budget_resume_claims_run_id
    ON budget_resume_claims (run_id);

ALTER TABLE run_state
    ADD COLUMN IF NOT EXISTS enforcement_version           BIGINT  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS enforcement_delivered_version BIGINT  NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS stopped_by_person             BOOLEAN NOT NULL DEFAULT FALSE;
