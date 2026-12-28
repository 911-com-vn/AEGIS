-- 0056_factory_agent_memory_pool.sql
-- Wave Mem-1: Multi-tenant Factory & Agent Shared Memory Pool (with Provenance,
-- locked/user_saved LRU protection, and Blind Review isolation) + Memory
-- Provider Control Plane Bindings. Up-only and idempotent.

CREATE TABLE IF NOT EXISTS memory_entries (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL,
    scope_kind   TEXT NOT NULL CHECK (scope_kind IN ('workspace', 'factory', 'agent')),
    scope_id     TEXT NOT NULL,
    team_id      TEXT NOT NULL DEFAULT '',
    kind         TEXT NOT NULL DEFAULT 'fact'
                 CHECK (kind IN ('fact', 'rule', 'lesson', 'playbook', 'decision')),
    title        TEXT NOT NULL DEFAULT '',
    content      TEXT NOT NULL,
    locked       BOOLEAN NOT NULL DEFAULT FALSE,
    user_saved   BOOLEAN NOT NULL DEFAULT FALSE,
    archived     BOOLEAN NOT NULL DEFAULT FALSE,
    provenance   JSONB NOT NULL DEFAULT '{}'::jsonb,
    use_count    INT NOT NULL DEFAULT 0,
    last_used_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_by   TEXT NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS memory_entries_ws_scope_idx
    ON memory_entries (workspace_id, scope_kind, scope_id, archived);

CREATE INDEX IF NOT EXISTS memory_entries_ws_used_idx
    ON memory_entries (workspace_id, last_used_at DESC);

CREATE TABLE IF NOT EXISTS memory_bindings (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL,
    target_kind  TEXT NOT NULL CHECK (target_kind IN ('workspace', 'factory', 'agent')),
    target_id    TEXT NOT NULL,
    provider_key TEXT NOT NULL DEFAULT 'postgres_builtin'
                 CHECK (provider_key IN ('postgres_builtin', 'local_markdown', 'mcp_mem0', 'mcp_cognee', 'mcp_zep')),
    config       JSONB NOT NULL DEFAULT '{}'::jsonb,
    auto_hydrate BOOLEAN NOT NULL DEFAULT TRUE,
    auto_capture BOOLEAN NOT NULL DEFAULT FALSE,
    updated_by   TEXT NOT NULL DEFAULT '',
    updated_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, target_kind, target_id)
);

CREATE INDEX IF NOT EXISTS memory_bindings_ws_idx
    ON memory_bindings (workspace_id, target_kind, target_id);
