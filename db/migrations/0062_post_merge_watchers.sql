-- 0061_post_merge_watchers.sql
-- Wave 3: Post-Merge Watcher 4-Step Autonomy Ladder (Watch -> Explain -> Suggest -> Act)
-- Monitors 3 graphs (error_rate, latency_p95_ms, throughput_rpm) for 24h after merge.

CREATE TABLE IF NOT EXISTS factory_watcher_policies (
    workspace_id            TEXT        NOT NULL,
    factory_id              TEXT        NOT NULL,
    autonomy_level          TEXT        NOT NULL DEFAULT 'watch' CHECK (autonomy_level IN ('watch', 'explain', 'suggest', 'act')),
    watch_window_hours      INTEGER     NOT NULL DEFAULT 24 CHECK (watch_window_hours >= 1 AND watch_window_hours <= 168),
    poll_interval_minutes   INTEGER     NOT NULL DEFAULT 10 CHECK (poll_interval_minutes >= 1 AND poll_interval_minutes <= 60),
    consecutive_clean_runs  INTEGER     NOT NULL DEFAULT 0,
    explain_agreements      INTEGER     NOT NULL DEFAULT 0,
    explain_total           INTEGER     NOT NULL DEFAULT 0,
    metrics_webhook_url     TEXT        NOT NULL DEFAULT '',
    kill_switch_enabled     BOOLEAN     NOT NULL DEFAULT FALSE,
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, factory_id)
);

CREATE TABLE IF NOT EXISTS factory_post_merge_watches (
    id                  TEXT        PRIMARY KEY,
    workspace_id        TEXT        NOT NULL,
    factory_id          TEXT        NOT NULL,
    work_item_id        TEXT        NOT NULL DEFAULT '',
    repo                TEXT        NOT NULL DEFAULT '',
    pr_number           INTEGER     NOT NULL DEFAULT 0,
    merge_commit_sha    TEXT        NOT NULL DEFAULT '',
    risk_level          TEXT        NOT NULL DEFAULT 'medium' CHECK (risk_level IN ('low', 'medium', 'high')),
    touched_paths_json  JSONB       NOT NULL DEFAULT '[]'::jsonb,
    undo_plan           TEXT        NOT NULL DEFAULT '',
    rollout_stage       TEXT        NOT NULL DEFAULT '1pct' CHECK (rollout_stage IN ('1pct', '10pct', '100pct', 'closed')),
    status              TEXT        NOT NULL DEFAULT 'watching' CHECK (status IN ('watching', 'alert', 'explained', 'undo_suggested', 'undo_executed', 'closed')),
    baseline_metrics    JSONB       NOT NULL DEFAULT '{}'::jsonb,
    latest_metrics      JSONB       NOT NULL DEFAULT '{}'::jsonb,
    anomaly_summary     TEXT        NOT NULL DEFAULT '',
    explanation_text    TEXT        NOT NULL DEFAULT '',
    human_agreed        BOOLEAN,
    started_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at          TIMESTAMPTZ NOT NULL DEFAULT (NOW() + INTERVAL '24 hours'),
    closed_at           TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_post_merge_watches_ws_status
    ON factory_post_merge_watches (workspace_id, factory_id, status, started_at DESC);

CREATE TABLE IF NOT EXISTS factory_watch_samples (
    id              BIGSERIAL        PRIMARY KEY,
    watch_id        TEXT             NOT NULL REFERENCES factory_post_merge_watches(id) ON DELETE CASCADE,
    workspace_id    TEXT             NOT NULL,
    error_rate      DOUBLE PRECISION NOT NULL DEFAULT 0,
    latency_p95_ms  DOUBLE PRECISION NOT NULL DEFAULT 0,
    throughput_rpm  DOUBLE PRECISION NOT NULL DEFAULT 0,
    anomaly_detected BOOLEAN         NOT NULL DEFAULT FALSE,
    sampled_at      TIMESTAMPTZ      NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS idx_watch_samples_watch
    ON factory_watch_samples (watch_id, sampled_at DESC);
