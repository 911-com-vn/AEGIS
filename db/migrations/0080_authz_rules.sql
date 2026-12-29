-- 0080_authz_rules.sql
-- AG-22: deny rules for one factory or run of a workspace. Without a row,
-- access is what the token of the caller gives. Up-only.
-- (0079 is taken by the open branch claude/two-gateways-wip.)

CREATE TABLE IF NOT EXISTS authz_rules (
    id            TEXT        PRIMARY KEY,
    workspace_id  TEXT        NOT NULL,
    subject       TEXT        NOT NULL,   -- user or account id, group, flag, or '*'
    resource_type TEXT        NOT NULL CHECK (resource_type IN ('factory', 'run')),
    resource_id   TEXT        NOT NULL,   -- an id, or '*'
    action        TEXT        NOT NULL CHECK (action IN ('read', 'write', '*')),
    created_by    TEXT        NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, subject, resource_type, resource_id, action)
);
