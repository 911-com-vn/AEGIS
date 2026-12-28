-- 0054_permission_grants_interactions.sql
-- Paperclip -> AEGIS Wave Org-2: Normalized Fine-Grained Permission Grants
-- (with scope JSONB) and 11-control Agent-to-Agent Interaction Policies.
-- Up-only and idempotent.

CREATE TABLE IF NOT EXISTS principal_permission_grants (
    id             TEXT PRIMARY KEY,
    workspace_id   TEXT NOT NULL,
    principal_kind TEXT NOT NULL CHECK (principal_kind IN ('human', 'agent')),
    principal_id   TEXT NOT NULL,
    permission_key TEXT NOT NULL,
    scope          JSONB NOT NULL DEFAULT '{}'::jsonb,
    granted_by     TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, principal_kind, principal_id, permission_key)
);

CREATE INDEX IF NOT EXISTS principal_permission_grants_ws_perm_idx
    ON principal_permission_grants (workspace_id, permission_key);

CREATE INDEX IF NOT EXISTS principal_permission_grants_principal_idx
    ON principal_permission_grants (workspace_id, principal_id);

CREATE TABLE IF NOT EXISTS agent_interaction_policies (
    workspace_id TEXT NOT NULL,
    agent_id     TEXT NOT NULL,
    overrides    JSONB NOT NULL DEFAULT '{}'::jsonb,
    updated_by   TEXT NOT NULL DEFAULT '',
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, agent_id)
);
