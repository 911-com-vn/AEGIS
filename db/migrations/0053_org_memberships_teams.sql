-- 0053_org_memberships_teams.sql
-- Paperclip -> AEGIS Wave Org-1: Normalized Workspace Memberships (per-workspace
-- roles for both humans and agents) and Teams/Departments with team_private
-- visibility support. Up-only and idempotent.

CREATE TABLE IF NOT EXISTS workspace_memberships (
    id             TEXT PRIMARY KEY,
    workspace_id   TEXT NOT NULL,
    principal_kind TEXT NOT NULL CHECK (principal_kind IN ('human', 'agent')),
    principal_id   TEXT NOT NULL,
    role           TEXT NOT NULL DEFAULT 'operator'
                   CHECK (role IN ('owner', 'admin', 'operator', 'viewer')),
    status         TEXT NOT NULL DEFAULT 'active'
                   CHECK (status IN ('pending', 'active', 'suspended')),
    added_by       TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, principal_kind, principal_id)
);

CREATE INDEX IF NOT EXISTS workspace_memberships_principal_idx
    ON workspace_memberships (principal_id, status);

CREATE INDEX IF NOT EXISTS workspace_memberships_ws_status_idx
    ON workspace_memberships (workspace_id, status);

CREATE TABLE IF NOT EXISTS org_teams (
    id                          TEXT PRIMARY KEY,
    workspace_id                TEXT NOT NULL,
    slug                        TEXT NOT NULL,
    name                        TEXT NOT NULL,
    description                 TEXT NOT NULL DEFAULT '',
    dept_id                     TEXT NOT NULL DEFAULT '',
    default_resource_visibility TEXT NOT NULL DEFAULT 'team_private'
                                CHECK (default_resource_visibility IN ('workspace_open', 'team_private')),
    created_by                  TEXT NOT NULL DEFAULT '',
    archived_at                 TIMESTAMPTZ,
    created_at                  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at                  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS org_teams_ws_slug_active_uq
    ON org_teams (workspace_id, slug)
    WHERE archived_at IS NULL;

CREATE INDEX IF NOT EXISTS org_teams_ws_idx
    ON org_teams (workspace_id);

CREATE TABLE IF NOT EXISTS org_team_members (
    id             TEXT PRIMARY KEY,
    workspace_id   TEXT NOT NULL,
    team_id        TEXT NOT NULL REFERENCES org_teams(id) ON DELETE CASCADE,
    principal_kind TEXT NOT NULL CHECK (principal_kind IN ('human', 'agent')),
    principal_id   TEXT NOT NULL,
    role           TEXT NOT NULL DEFAULT 'member'
                   CHECK (role IN ('lead', 'member')),
    added_by       TEXT NOT NULL DEFAULT '',
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (team_id, principal_kind, principal_id)
);

CREATE INDEX IF NOT EXISTS org_team_members_lookup_idx
    ON org_team_members (workspace_id, principal_kind, principal_id, team_id);
