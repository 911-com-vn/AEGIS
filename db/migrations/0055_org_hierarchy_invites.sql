-- 0055_org_hierarchy_invites.sql
-- Paperclip -> AEGIS Wave Org-3: Acyclic Org Reporting Hierarchy (Org Chart &
-- Chain of Command) and Symmetric Invite + Join-Request Onboarding (SHA-256
-- token hashes only). Up-only and idempotent.

CREATE TABLE IF NOT EXISTS org_reporting_edges (
    workspace_id   TEXT NOT NULL,
    subordinate_id TEXT NOT NULL,
    manager_id     TEXT NOT NULL,
    updated_by     TEXT NOT NULL DEFAULT '',
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (workspace_id, subordinate_id),
    CHECK (subordinate_id <> manager_id)
);

CREATE INDEX IF NOT EXISTS org_reporting_edges_manager_idx
    ON org_reporting_edges (workspace_id, manager_id);

CREATE TABLE IF NOT EXISTS workspace_invites (
    id                 TEXT PRIMARY KEY,
    workspace_id       TEXT NOT NULL,
    token_hash         TEXT NOT NULL UNIQUE,
    allowed_join_types TEXT NOT NULL DEFAULT 'both'
                       CHECK (allowed_join_types IN ('human', 'agent', 'both')),
    default_role       TEXT NOT NULL DEFAULT 'operator'
                       CHECK (default_role IN ('owner', 'admin', 'operator', 'viewer')),
    default_grants     JSONB NOT NULL DEFAULT '[]'::jsonb,
    expires_at         TIMESTAMPTZ NOT NULL,
    invited_by         TEXT NOT NULL DEFAULT '',
    revoked_at         TIMESTAMPTZ,
    accepted_at        TIMESTAMPTZ,
    created_at         TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS workspace_invites_ws_idx
    ON workspace_invites (workspace_id, created_at DESC);

CREATE TABLE IF NOT EXISTS join_requests (
    id                       TEXT PRIMARY KEY,
    invite_id                TEXT NOT NULL REFERENCES workspace_invites(id) ON DELETE CASCADE,
    workspace_id             TEXT NOT NULL,
    request_type             TEXT NOT NULL CHECK (request_type IN ('human', 'agent')),
    status                   TEXT NOT NULL DEFAULT 'pending_approval'
                             CHECK (status IN ('pending_approval', 'approved', 'rejected')),
    principal_id             TEXT NOT NULL DEFAULT '',
    email_snapshot           TEXT NOT NULL DEFAULT '',
    agent_name               TEXT NOT NULL DEFAULT '',
    capabilities             TEXT NOT NULL DEFAULT '',
    claim_secret_hash        TEXT,
    claim_secret_expires_at  TIMESTAMPTZ,
    claim_secret_consumed_at TIMESTAMPTZ,
    reviewed_by              TEXT NOT NULL DEFAULT '',
    reviewed_at              TIMESTAMPTZ,
    created_at               TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS join_requests_ws_status_idx
    ON join_requests (workspace_id, status, created_at DESC);
