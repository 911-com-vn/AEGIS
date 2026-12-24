-- 0024_orca_openbot_100.sql — Durable storage for OpenBot + Orca backlog
-- (F17-Δ4..Δ10 + F21+, up-only, 1 transaction, strictly complies with R7).

BEGIN;

CREATE TABLE IF NOT EXISTS mcp_servers (
    name            TEXT PRIMARY KEY,
    transport       TEXT NOT NULL CHECK (transport IN ('stdio','http','sse')),
    command         TEXT,
    args            JSONB NOT NULL DEFAULT '[]'::jsonb,
    url             TEXT,
    env_refs        JSONB NOT NULL DEFAULT '{}'::jsonb,
    header_refs     JSONB NOT NULL DEFAULT '{}'::jsonb,
    tool_allowlist  JSONB NOT NULL DEFAULT '[]'::jsonb,
    tool_denylist   JSONB NOT NULL DEFAULT '[]'::jsonb,
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS mcp_agent_grants (
    agent_id        TEXT NOT NULL,
    server_name     TEXT NOT NULL REFERENCES mcp_servers(name) ON DELETE CASCADE,
    allowed         BOOLEAN NOT NULL DEFAULT FALSE,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (agent_id, server_name)
);

CREATE TABLE IF NOT EXISTS oauth_relay_sessions (
    state           TEXT PRIMARY KEY,
    node_id         TEXT NOT NULL,
    provider        TEXT NOT NULL,
    completed       BOOLEAN NOT NULL DEFAULT FALSE,
    code_ref        TEXT,
    error_text      TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at      TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS oauth_relay_expires_idx ON oauth_relay_sessions (expires_at);

CREATE TABLE IF NOT EXISTS run_followup_queue (
    id              TEXT PRIMARY KEY,
    run_id          TEXT NOT NULL,
    body_text       TEXT NOT NULL,
    author          TEXT,
    busy_mode       TEXT NOT NULL DEFAULT 'queue' CHECK (busy_mode IN ('queue','steer','interrupt')),
    paused          BOOLEAN NOT NULL DEFAULT FALSE,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS run_followup_queue_run_idx ON run_followup_queue (run_id, created_at);

CREATE TABLE IF NOT EXISTS approval_cards (
    approval_id     TEXT PRIMARY KEY,
    run_id          TEXT NOT NULL,
    action          TEXT NOT NULL,
    summary         TEXT NOT NULL,
    state           TEXT NOT NULL DEFAULT 'open' CHECK (state IN ('open','resolved','expired')),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS approval_cards_state_idx ON approval_cards (state, run_id);

CREATE TABLE IF NOT EXISTS approval_automation_policies (
    agent_id        TEXT PRIMARY KEY,
    auto_approve    BOOLEAN NOT NULL DEFAULT FALSE,
    schema_version  INT NOT NULL DEFAULT 3,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS webhook_call_history (
    call_id         TEXT PRIMARY KEY,
    rule_id         TEXT NOT NULL,
    source          TEXT NOT NULL,
    outcome         TEXT NOT NULL CHECK (outcome IN ('accepted','skipped','failed')),
    skip_reason     TEXT,
    received_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS webhook_call_history_rule_idx ON webhook_call_history (rule_id, received_at DESC);

CREATE TABLE IF NOT EXISTS local_skill_revisions (
    skill_id        TEXT NOT NULL,
    revision        INT NOT NULL,
    sha256          TEXT NOT NULL,
    bundle_path     TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (skill_id, revision)
);

CREATE TABLE IF NOT EXISTS local_skill_installs (
    agent_id        TEXT NOT NULL,
    skill_id        TEXT NOT NULL,
    revision        INT NOT NULL,
    sha256          TEXT NOT NULL,
    local_sha256    TEXT NOT NULL,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (agent_id, skill_id)
);

CREATE TABLE IF NOT EXISTS branch_claims (
    repo            TEXT NOT NULL,
    branch          TEXT NOT NULL,
    owner_run_id    TEXT NOT NULL,
    claimed_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (repo, branch)
);

CREATE TABLE IF NOT EXISTS non_secret_state_snapshots (
    id                  BIGSERIAL PRIMARY KEY,
    written_at          TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    revoked_sessions    JSONB NOT NULL DEFAULT '[]'::jsonb,
    revoked_principals  JSONB NOT NULL DEFAULT '[]'::jsonb,
    cutoff_unix         BIGINT NOT NULL DEFAULT 0
);

COMMIT;
