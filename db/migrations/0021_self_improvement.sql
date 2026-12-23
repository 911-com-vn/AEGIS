-- F20: Self-improvement + Metrics + Artifacts/Preview. Up-only, 1 transaction (R7);
-- never edit shipped migrations. No cross-FK to F15-F19 tables (F18 convention):
-- IDs to scorer_results / work_items / stage_runs / benchmark_runs / PRs are kept as text.
-- Internal F20 FKs (improvement_failures, factory_pr_events) use ON DELETE CASCADE.

BEGIN;

CREATE TABLE IF NOT EXISTS improvement_proposals (
    id                   TEXT PRIMARY KEY,                    -- imp_<ULID>, một đợt cho (factory, worker)
    workspace_id         TEXT NOT NULL,
    factory_id           TEXT NOT NULL,
    worker_slug          TEXT NOT NULL,                       -- '_task' khi failure target='task'
    target               TEXT NOT NULL DEFAULT 'definition' CHECK (target IN ('definition','app_code')),
    mode                 TEXT NOT NULL CHECK (mode IN ('definition_pr','console_proposal')),
    trigger              TEXT NOT NULL CHECK (trigger IN ('threshold','age','manual')),
    status               TEXT NOT NULL CHECK (status IN ('queued','running','evaluating','proposed','pr_opened','accepted','rejected','expired','failed','cancelled')),
    title                TEXT NOT NULL DEFAULT '',
    summary_md           TEXT NOT NULL DEFAULT '',
    proposal_md          TEXT,
    diff_patch           TEXT,
    files_changed        JSONB NOT NULL DEFAULT '[]',
    harness_components   JSONB NOT NULL DEFAULT '[]',        -- F20-D10: prompt|skill|router|tool_config|app_code
    benchmark_run_id     TEXT,                               -- F20-D9: brun_<ULID> từ F18 regression gate
    eval_summary         JSONB,                              -- {baseline_score,candidate_score,score_delta,pass_rate_delta,cost_delta_tenths,duration_delta_ms,regressions[]}
    regression_section   TEXT NOT NULL DEFAULT '',           -- '## Regressions addressed' đã render
    failure_count        INT NOT NULL DEFAULT 0,
    run_id               TEXT,                               -- run_<...> follow-up run
    pr_id                TEXT,                               -- pr_<ULID>
    pr_url               TEXT,
    pr_number            INT,
    pr_repo              TEXT,
    pr_branch            TEXT,
    approval_id          TEXT,
    reviewer_type        TEXT CHECK (reviewer_type IN ('admins','team','custom','none')),
    reviewer             TEXT,
    decided_by           TEXT,
    decided_at           TIMESTAMPTZ,
    decision_reason      TEXT,
    decision_evidence_id TEXT,                               -- dev_<ULID>
    decision_evidence    JSONB,
    failure_reason       TEXT,
    base_sha             TEXT,
    created_by           TEXT NOT NULL,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    started_at           TIMESTAMPTZ,
    proposed_at          TIMESTAMPTZ,
    pr_opened_at         TIMESTAMPTZ,
    closed_at            TIMESTAMPTZ,
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- 1 proposal active/(factory,worker): chống bão follow-up run trùng (partial unique)
CREATE UNIQUE INDEX IF NOT EXISTS improvement_proposals_active_uq ON improvement_proposals (factory_id, worker_slug)
    WHERE status IN ('queued','running','evaluating','proposed','pr_opened');
CREATE INDEX IF NOT EXISTS improvement_proposals_factory_idx ON improvement_proposals (factory_id, created_at DESC);

CREATE TABLE IF NOT EXISTS improvement_failures (
    proposal_id      TEXT NOT NULL REFERENCES improvement_proposals(id) ON DELETE CASCADE,
    scorer_result_id TEXT NOT NULL,                          -- scor_<ULID>
    work_item_id     TEXT,                                   -- wi_<ULID>
    run_id           TEXT,                                   -- run_<...>
    worker_slug      TEXT,
    scorer_slug      TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (proposal_id, scorer_result_id)
);
CREATE INDEX IF NOT EXISTS improvement_failures_result_idx ON improvement_failures (scorer_result_id);

CREATE TABLE IF NOT EXISTS artifacts (
    id             TEXT PRIMARY KEY,                         -- art_<ULID>
    workspace_id   TEXT NOT NULL,
    factory_id     TEXT NOT NULL,
    work_item_id   TEXT,
    stage_run_id   TEXT,
    improvement_id TEXT,
    kind           TEXT NOT NULL CHECK (kind IN ('plan','screenshot','recording','report','pr_link','preview_url')),
    title          TEXT NOT NULL DEFAULT '',
    description    TEXT,
    mime_type      TEXT,
    size_bytes     BIGINT CHECK (size_bytes >= 0),
    sha256         TEXT,
    storage_key    TEXT,
    url            TEXT,
    meta           JSONB NOT NULL DEFAULT '{}',
    created_by     TEXT NOT NULL,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    expires_at     TIMESTAMPTZ,
    revoked_at     TIMESTAMPTZ,
    CONSTRAINT artifacts_locator CHECK ((kind IN ('pr_link','preview_url') AND url IS NOT NULL)
        OR (kind IN ('plan','screenshot','recording','report') AND (storage_key IS NOT NULL OR url IS NOT NULL)))
);
CREATE INDEX IF NOT EXISTS artifacts_work_item_idx ON artifacts (work_item_id, created_at DESC) WHERE work_item_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS artifacts_factory_idx ON artifacts (factory_id, created_at DESC);

CREATE TABLE IF NOT EXISTS factory_pull_requests (
    id                     TEXT PRIMARY KEY,                 -- pr_<ULID>
    workspace_id           TEXT NOT NULL,
    factory_id             TEXT,
    work_item_id           TEXT,
    improvement_id         TEXT,
    repo                   TEXT NOT NULL,
    number                 INT NOT NULL,
    url                    TEXT NOT NULL,
    title                  TEXT,
    author                 TEXT,
    author_type            TEXT NOT NULL DEFAULT 'human' CHECK (author_type IN ('human','bot','agent')),
    state                  TEXT NOT NULL CHECK (state IN ('open','merged','closed')),
    head_branch            TEXT,
    head_sha               TEXT,
    merge_commit_sha       TEXT,
    kickoff_at             TIMESTAMPTZ,
    opened_at              TIMESTAMPTZ NOT NULL,
    first_review_at        TIMESTAMPTZ,
    first_human_review_at  TIMESTAMPTZ,
    merged_at              TIMESTAMPTZ,
    closed_at              TIMESTAMPTZ,
    last_activity_at       TIMESTAMPTZ,
    human_touchpoints      INT NOT NULL DEFAULT 0,
    reverted_by_pr         TEXT,
    revert_detected_at     TIMESTAMPTZ,
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (repo, number)
);
CREATE INDEX IF NOT EXISTS factory_pr_repo_merged_idx ON factory_pull_requests (repo, merged_at);
CREATE INDEX IF NOT EXISTS factory_pr_work_item_idx ON factory_pull_requests (work_item_id) WHERE work_item_id IS NOT NULL;

CREATE TABLE IF NOT EXISTS factory_pr_events (
    id           BIGSERIAL PRIMARY KEY,
    pr_id        TEXT NOT NULL REFERENCES factory_pull_requests(id) ON DELETE CASCADE,
    dedupe_key   TEXT NOT NULL UNIQUE,                       -- delivery_id|event_kind|review_id|comment_id
    kind         TEXT NOT NULL CHECK (kind IN ('opened','review_requested','review_submitted','comment','synchronize','merged','closed','reopened','revert_detected')),
    actor        TEXT,
    actor_type   TEXT NOT NULL DEFAULT 'human' CHECK (actor_type IN ('human','bot','agent')),
    occurred_at  TIMESTAMPTZ NOT NULL,
    payload      JSONB NOT NULL DEFAULT '{}'
);
CREATE INDEX IF NOT EXISTS factory_pr_events_pr_idx ON factory_pr_events (pr_id, occurred_at);

CREATE TABLE IF NOT EXISTS metrics_snapshots (
    id             TEXT PRIMARY KEY,                         -- ms_<ULID>
    workspace_id   TEXT NOT NULL,
    factory_id     TEXT NOT NULL,
    granularity    TEXT NOT NULL CHECK (granularity IN ('day','week','month','custom')),
    window_from    TIMESTAMPTZ NOT NULL,
    window_to      TIMESTAMPTZ NOT NULL,
    as_of          TIMESTAMPTZ NOT NULL,
    schema_version INT NOT NULL DEFAULT 1,
    payload        JSONB NOT NULL,
    computed_by    TEXT NOT NULL CHECK (computed_by IN ('on_demand','hourly','backfill')),
    compute_ms     INT,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (factory_id, granularity, window_from, window_to)
);

-- View nguồn Spend: inference = spent - runtime_charge (0013: runtime là subset của spent)
CREATE OR REPLACE VIEW v_factory_task_spend AS
SELECT b.task_id, b.spent_cents, b.runtime_charge_cents, b.runtime_ms,
       (b.spent_cents - b.runtime_charge_cents) AS inference_tenths, b.updated_at
FROM task_budget b;

COMMIT;
