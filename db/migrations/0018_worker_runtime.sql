-- F17 worker runtime — spec 2026-12-21-aegis-f17-workers-skills-router-design.md §4.
-- Up-only, 1 transaction; never edit shipped migrations (R7).
-- Does not ALTER any F16 tables; links to F16 via stage_run_id / run_id.

CREATE TABLE IF NOT EXISTS worker_snapshots (
    id              TEXT PRIMARY KEY CHECK (id ~ '^wsnap_[0-9A-HJKMNP-TV-Z]{26}$'),
    work_item_id    TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    factory_id      TEXT NOT NULL REFERENCES factories(id) ON DELETE CASCADE,
    definition_id   TEXT NOT NULL REFERENCES factory_definitions(id),
    worker_name     TEXT NOT NULL,
    worker_role     TEXT NOT NULL,
    engine          TEXT NOT NULL,
    model           TEXT,
    profile         TEXT,
    router          TEXT,
    snapshot_sha256 TEXT NOT NULL CHECK (snapshot_sha256 ~ '^[0-9a-f]{64}$'),
    effective       JSONB NOT NULL,
    instructions    TEXT NOT NULL,
    skills          JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (work_item_id, worker_name)
);

CREATE INDEX IF NOT EXISTS worker_snapshots_factory_idx
    ON worker_snapshots (factory_id, definition_id);

CREATE TABLE IF NOT EXISTS worker_invocations (
    id                 TEXT PRIMARY KEY CHECK (id ~ '^winv_[0-9A-HJKMNP-TV-Z]{26}$'),
    work_item_id       TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    stage_run_id       TEXT REFERENCES stage_runs(id) ON DELETE SET NULL,
    worker_snapshot_id TEXT NOT NULL REFERENCES worker_snapshots(id),
    worker_name        TEXT NOT NULL,
    stage              TEXT,
    attempt            INT NOT NULL DEFAULT 1,
    run_id             TEXT NOT NULL,
    task_id            TEXT NOT NULL,
    state              TEXT NOT NULL DEFAULT 'queued'
                       CHECK (state IN ('queued','running','succeeded','failed','cancelled')),
    engine             TEXT NOT NULL,
    model              TEXT,
    reasoning_level    TEXT,
    profile            TEXT,
    isolation          TEXT NOT NULL DEFAULT 'container'
                       CHECK (isolation IN ('container','gvisor','microvm')),
    workload_jti       TEXT,
    router             TEXT,
    router_decision    JSONB,
    prompt_sha256      TEXT NOT NULL,
    prompt_tokens_est  INT NOT NULL,
    skill_names        TEXT[] NOT NULL DEFAULT '{}',
    budget_cap_tenths  BIGINT,
    error_code         TEXT,
    error              TEXT,
    started_at         TIMESTAMPTZ,
    finished_at        TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS worker_invocations_run_uidx
    ON worker_invocations (run_id);
CREATE INDEX IF NOT EXISTS worker_invocations_work_item_idx
    ON worker_invocations (work_item_id, created_at DESC);
CREATE INDEX IF NOT EXISTS worker_invocations_stage_run_idx
    ON worker_invocations (stage_run_id);
CREATE INDEX IF NOT EXISTS worker_invocations_active_idx
    ON worker_invocations (state)
    WHERE state IN ('queued','running');
