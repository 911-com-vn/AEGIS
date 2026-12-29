-- 0077_external_agents_a2a.sql — Dify Wave D3 (DF-11..DF-13, up-only, R7).
-- BYOA External Agents (A2A 1.0) with immutable connection revisions,
-- binding_epoch, separate facts model, usage provenance (0 vs NULL), and tombstones.

BEGIN;

CREATE TABLE IF NOT EXISTS external_agent_heads (
    id                  TEXT PRIMARY KEY,
    workspace_id        TEXT NOT NULL,
    display_name        TEXT NOT NULL,
    active_revision_id  TEXT,
    enabled             BOOLEAN NOT NULL DEFAULT FALSE,
    binding_epoch       BIGINT NOT NULL DEFAULT 1,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS external_agent_heads_ws_idx ON external_agent_heads (workspace_id);

CREATE TABLE IF NOT EXISTS external_agent_revisions (
    id              TEXT PRIMARY KEY,
    agent_id        TEXT NOT NULL REFERENCES external_agent_heads(id) ON DELETE RESTRICT,
    revision_no     INT NOT NULL,
    endpoint_url    TEXT NOT NULL,
    auth_kind       TEXT NOT NULL CHECK (auth_kind IN ('none','bearer')),
    secret_ref      TEXT NOT NULL DEFAULT '',
    card_json       JSONB NOT NULL DEFAULT '{}'::jsonb,
    saved_by        TEXT NOT NULL,
    saved_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    verified_at     TIMESTAMPTZ,
    UNIQUE (agent_id, revision_no)
);

CREATE TABLE IF NOT EXISTS external_agent_invocations (
    id                  TEXT PRIMARY KEY,
    workspace_id        TEXT NOT NULL,
    agent_id            TEXT NOT NULL,
    revision_id         TEXT NOT NULL,
    binding_epoch       BIGINT NOT NULL,
    work_item_id        TEXT,
    stage_run_id        TEXT,
    remote_task_id      TEXT,
    local_wait_state    TEXT NOT NULL CHECK (local_wait_state IN ('pending','waiting','stopped','completed','failed','unknown')),
    remote_task_state   TEXT NOT NULL DEFAULT 'unknown',
    cancel_outcome      TEXT NOT NULL DEFAULT 'none',
    trace_ref           TEXT,
    exporter_ack        TEXT NOT NULL DEFAULT 'none',
    input_tokens        INT,
    output_tokens       INT,
    idempotency_key     TEXT NOT NULL,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, idempotency_key)
);

CREATE TABLE IF NOT EXISTS external_agent_commands (
    id              BIGSERIAL PRIMARY KEY,
    invocation_id   TEXT NOT NULL REFERENCES external_agent_invocations(id) ON DELETE RESTRICT,
    kind            TEXT NOT NULL CHECK (kind IN ('send','query','cancel','wake')),
    status          TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','succeeded','failed','uncertain')),
    lease_owner     TEXT,
    lease_until     TIMESTAMPTZ,
    attempts        INT NOT NULL DEFAULT 0,
    last_error      TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (invocation_id, kind)
);

CREATE TABLE IF NOT EXISTS data_tombstones (
    entity_kind     TEXT NOT NULL,
    entity_id       TEXT NOT NULL,
    workspace_id    TEXT NOT NULL,
    deleted_by      TEXT NOT NULL,
    deleted_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (entity_kind, entity_id)
);
CREATE INDEX IF NOT EXISTS data_tombstones_ws_idx ON data_tombstones (workspace_id, deleted_at DESC);

COMMIT;
