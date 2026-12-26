-- 0032_workspaces_registry.sql
-- Persistent workspace registry replacing in-memory map in admin_console_data_routes.go,
-- adding explicit per-workspace llm_mode (§0.5), description, and soft archive (§27.7).
-- Up-only and idempotent; never edits shipped migrations 0005-0031.

CREATE TABLE IF NOT EXISTS workspaces (
    workspace_id  TEXT PRIMARY KEY,
    display_name  TEXT NOT NULL,
    datasource_id TEXT NOT NULL DEFAULT 'pg-main',
    llm_mode      TEXT NOT NULL DEFAULT 'hybrid' CHECK (llm_mode IN ('sovereign', 'hybrid', 'cloud')),
    description   TEXT NOT NULL DEFAULT '',
    archived      BOOLEAN NOT NULL DEFAULT FALSE,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS workspaces_archived_mode_idx ON workspaces (archived, llm_mode);
