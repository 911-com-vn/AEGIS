-- 0060_factory_scoreboard_model_race.sql
-- Wave 2: 10-Second PR Evidence Card persistence, 5-Metric Scoreboard settings,
-- and Monthly 10-Job Private Model Race benchmark tables.

CREATE TABLE IF NOT EXISTS factory_pr_cards (
    id                 TEXT        PRIMARY KEY,
    workspace_id       TEXT        NOT NULL,
    factory_id         TEXT        NOT NULL DEFAULT '',
    work_item_id       TEXT        NOT NULL,
    pr_number          INTEGER     NOT NULL DEFAULT 0,
    repo               TEXT        NOT NULL DEFAULT '',
    why_summary        TEXT        NOT NULL,
    proof_json         JSONB       NOT NULL DEFAULT '{}'::jsonb,
    review_score       INTEGER     NOT NULL DEFAULT 0 CHECK (review_score >= 0 AND review_score <= 5),
    review_rounds      INTEGER     NOT NULL DEFAULT 0,
    reviewer_model     TEXT        NOT NULL DEFAULT '',
    builder_model      TEXT        NOT NULL DEFAULT '',
    risk_level         TEXT        NOT NULL DEFAULT 'medium' CHECK (risk_level IN ('low', 'medium', 'high')),
    risk_reasons_json  JSONB       NOT NULL DEFAULT '[]'::jsonb,
    undo_plan          TEXT        NOT NULL,
    files_changed      INTEGER     NOT NULL DEFAULT 0,
    added_lines        INTEGER     NOT NULL DEFAULT 0,
    deleted_lines      INTEGER     NOT NULL DEFAULT 0,
    rendered_markdown  TEXT        NOT NULL DEFAULT '',
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_factory_pr_cards_ws_wi
    ON factory_pr_cards (workspace_id, work_item_id, created_at DESC);

CREATE TABLE IF NOT EXISTS factory_scoreboard_settings (
    workspace_id            TEXT             PRIMARY KEY,
    human_review_hourly_usd DOUBLE PRECISION NOT NULL DEFAULT 120.0,
    target_merged_rate_pct  DOUBLE PRECISION NOT NULL DEFAULT 50.0,
    max_touches_threshold   DOUBLE PRECISION NOT NULL DEFAULT 2.0,
    updated_at              TIMESTAMPTZ      NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS factory_model_races (
    id             TEXT        PRIMARY KEY,
    workspace_id   TEXT        NOT NULL,
    factory_id     TEXT        NOT NULL DEFAULT '',
    name           TEXT        NOT NULL,
    is_private     BOOLEAN     NOT NULL DEFAULT TRUE,
    job_ids_json   JSONB       NOT NULL DEFAULT '[]'::jsonb,
    candidates_json JSONB      NOT NULL DEFAULT '[]'::jsonb,
    status         TEXT        NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'running', 'completed', 'failed')),
    winner_candidate TEXT      NOT NULL DEFAULT '',
    created_by     TEXT        NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_factory_model_races_ws
    ON factory_model_races (workspace_id, factory_id, created_at DESC);

CREATE TABLE IF NOT EXISTS factory_model_race_runs (
    id              TEXT             PRIMARY KEY,
    race_id         TEXT             NOT NULL REFERENCES factory_model_races(id) ON DELETE CASCADE,
    workspace_id    TEXT             NOT NULL,
    candidate_label TEXT             NOT NULL,
    engine          TEXT             NOT NULL,
    model           TEXT             NOT NULL,
    jobs_total      INTEGER          NOT NULL DEFAULT 0,
    jobs_passed     INTEGER          NOT NULL DEFAULT 0,
    total_ai_usd    DOUBLE PRECISION NOT NULL DEFAULT 0,
    human_review_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
    cost_per_pass_usd DOUBLE PRECISION NOT NULL DEFAULT 0,
    avg_duration_ms BIGINT           NOT NULL DEFAULT 0,
    details_json    JSONB            NOT NULL DEFAULT '[]'::jsonb,
    created_at      TIMESTAMPTZ      NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_factory_model_race_runs_race
    ON factory_model_race_runs (race_id, cost_per_pass_usd ASC);
