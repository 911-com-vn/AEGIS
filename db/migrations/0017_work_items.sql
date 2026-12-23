-- F16: Work Item + Blueprint runtime + Foreman + Gates + Decision Evidence.
-- Up-only, 1 transaction; never edit shipped migrations (R7).
-- Internal FKs use ON DELETE RESTRICT. No hard FK to F15 tables
-- (factory_id, definition_snapshot_id are soft TEXT refs verified by the service).

CREATE TABLE IF NOT EXISTS work_items (
    id                     TEXT PRIMARY KEY CHECK (id ~ '^wi_[0-9A-HJKMNP-TV-Z]{26}$'),
    factory_id             TEXT NOT NULL,
    workspace_id           TEXT NOT NULL,
    definition_snapshot_id TEXT NOT NULL,
    source                 TEXT NOT NULL,
    source_ref             JSONB NOT NULL DEFAULT '{}',
    idempotency_key        TEXT,
    title                  TEXT NOT NULL,
    body                   TEXT NOT NULL,
    state                  TEXT NOT NULL CHECK (state IN ('queued','running','awaiting_gate','awaiting_human','blocked','done','cancelled','failed')),
    current_stage          TEXT,
    current_scope          JSONB NOT NULL DEFAULT '[]',
    state_version          BIGINT NOT NULL DEFAULT 0,
    active_stage_run_id    TEXT,
    budget_task_id         TEXT NOT NULL CHECK (budget_task_id ~ '^tsk_[0-9A-HJKMNP-TV-Z]{26}$'),
    budget_limit_tenths    BIGINT NOT NULL DEFAULT 0,
    result                 JSONB NOT NULL DEFAULT '{}',
    created_by             TEXT NOT NULL,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    terminal_at            TIMESTAMPTZ
);

CREATE UNIQUE INDEX IF NOT EXISTS work_items_idem_uq
    ON work_items (factory_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS work_items_factory_state_idx
    ON work_items (factory_id, state, created_at DESC);
CREATE INDEX IF NOT EXISTS work_items_active_idx
    ON work_items (state, updated_at)
    WHERE state IN ('queued','running','awaiting_gate','blocked');
CREATE INDEX IF NOT EXISTS work_items_pr_idx
    ON work_items ((result->>'pr_url'))
    WHERE result ? 'pr_url';

CREATE TABLE IF NOT EXISTS stage_runs (
    id            TEXT PRIMARY KEY CHECK (id ~ '^stgr_[0-9A-HJKMNP-TV-Z]{26}$'),
    work_item_id  TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
    stage         TEXT NOT NULL,
    kind          TEXT NOT NULL CHECK (kind IN ('stage','foreman_turn')),
    purpose       TEXT,
    worker        TEXT NOT NULL,
    attempt       INT NOT NULL DEFAULT 1,
    run_id        TEXT NOT NULL UNIQUE CHECK (run_id ~ '^run_[0-9A-HJKMNP-TV-Z]{26}$'),
    task_id       TEXT NOT NULL CHECK (task_id ~ '^tsk_[0-9A-HJKMNP-TV-Z]{26}$'),
    lane          TEXT NOT NULL DEFAULT 'slow',
    session_key   TEXT,
    state         TEXT NOT NULL CHECK (state IN ('queued','running','completed','failed','cancelled')),
    prompt_sha256 TEXT,
    started_at    TIMESTAMPTZ,
    ended_at      TIMESTAMPTZ,
    output_json   JSONB,
    output_text   TEXT,
    error_code    TEXT,
    error_message TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS stage_runs_wi_idx
    ON stage_runs (work_item_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS stage_runs_one_live_uq
    ON stage_runs (work_item_id)
    WHERE state IN ('queued','running');

CREATE TABLE IF NOT EXISTS work_item_events (
    id           BIGSERIAL PRIMARY KEY,
    work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
    seq          BIGINT NOT NULL,
    type         TEXT NOT NULL,
    actor_type   TEXT NOT NULL CHECK (actor_type IN ('human','agent','foreman','system','source')),
    actor_id     TEXT NOT NULL,
    stage_run_id TEXT,
    gate_id      TEXT,
    decision_id  TEXT,
    payload      JSONB NOT NULL DEFAULT '{}',
    occurred_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (work_item_id, seq)
);

CREATE INDEX IF NOT EXISTS work_item_events_wi_idx
    ON work_item_events (work_item_id, seq);

CREATE TABLE IF NOT EXISTS work_item_messages (
    id           BIGSERIAL PRIMARY KEY,
    work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
    role         TEXT NOT NULL CHECK (role IN ('user','foreman','stage','system')),
    actor_type   TEXT NOT NULL CHECK (actor_type IN ('human','agent','foreman','system','source')),
    actor_id     TEXT NOT NULL,
    message_kind TEXT NOT NULL DEFAULT 'chat' CHECK (message_kind IN ('chat','question','answer','gate','handoff','stage_report','notice')),
    body         TEXT NOT NULL,
    ref_kind     TEXT,
    ref_id       TEXT,
    run_id       TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS work_item_messages_wi_idx
    ON work_item_messages (work_item_id, id);

CREATE TABLE IF NOT EXISTS gate_decisions (
    id           TEXT PRIMARY KEY CHECK (id ~ '^gate_[0-9A-HJKMNP-TV-Z]{26}$'),
    work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
    stage_run_id TEXT NOT NULL REFERENCES stage_runs(id) ON DELETE RESTRICT,
    stage        TEXT NOT NULL,
    gate         TEXT NOT NULL,
    attempt      INT NOT NULL DEFAULT 1,
    approval_id  TEXT UNIQUE,
    decision     TEXT NOT NULL DEFAULT 'pending' CHECK (decision IN ('pending','approved','changes_requested','expired','cancelled','not_opened')),
    prompt       TEXT NOT NULL,
    outputs      TEXT NOT NULL,
    when_text    TEXT,
    evidence_id  TEXT,
    opened_by    TEXT NOT NULL,
    opened_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    decided_by   TEXT,
    decided_at   TIMESTAMPTZ,
    reason       TEXT,
    UNIQUE (stage_run_id, gate, attempt)
);

CREATE UNIQUE INDEX IF NOT EXISTS gate_decisions_active_uq
    ON gate_decisions (stage_run_id, gate)
    WHERE decision IN ('pending','approved','changes_requested');
CREATE INDEX IF NOT EXISTS gate_decisions_pending_idx
    ON gate_decisions (decision, opened_at)
    WHERE decision = 'pending';

CREATE TABLE IF NOT EXISTS decision_evidence (
    id            TEXT PRIMARY KEY CHECK (id ~ '^dev_[0-9A-HJKMNP-TV-Z]{26}$'),
    work_item_id  TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
    event_id      BIGINT,
    kind          TEXT NOT NULL CHECK (kind IN ('entry','gate_when','transition')),
    method        TEXT NOT NULL CHECK (method IN ('deterministic','foreman')),
    stage         TEXT,
    candidates    JSONB NOT NULL DEFAULT '[]',
    chosen        JSONB NOT NULL DEFAULT '{}',
    rationale     TEXT NOT NULL DEFAULT '',
    confidence    NUMERIC(4,3),
    inputs_sha256 TEXT NOT NULL,
    judge_run_id  TEXT,
    worker        TEXT,
    model         TEXT,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS decision_evidence_wi_idx
    ON decision_evidence (work_item_id, created_at);
