-- 0075_service_accounts.sql
-- AG-21: principals for machines. An account has its own scopes, expiry and spend
-- limit (principal_spend_limits), any number of tokens, and may be named as who
-- the unattended work of a factory or an automation runs as. Up-only, idempotent.

DO $$
DECLARE
    cname TEXT;
BEGIN
    FOR cname IN
        SELECT c.conname FROM pg_constraint c
         WHERE c.conrelid = 'principals'::regclass AND c.contype = 'c'
           AND pg_get_constraintdef(c.oid) ILIKE '%kind%'
    LOOP
        EXECUTE format('ALTER TABLE principals DROP CONSTRAINT %I', cname);
    END LOOP;
    ALTER TABLE principals ADD CONSTRAINT principals_kind_check
        CHECK (kind IN ('human', 'agent', 'service'));
END
$$;

CREATE TABLE IF NOT EXISTS service_accounts (
    id            TEXT PRIMARY KEY CHECK (id ~ '^svc_[a-z0-9_]+$'),
    workspace_id  TEXT NOT NULL,
    name          TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 80),
    scopes        TEXT[] NOT NULL DEFAULT '{}',
    factory_id    TEXT REFERENCES factories(id) ON DELETE RESTRICT, -- NULL = the whole workspace
    state         TEXT NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'disabled', 'revoked')),
    expires_at    TIMESTAMPTZ,
    created_by    TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_by    TEXT NOT NULL DEFAULT '',
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_used_at  TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS service_accounts_name_uidx
    ON service_accounts (workspace_id, name) WHERE state <> 'revoked';

-- The token itself is never stored.
CREATE TABLE IF NOT EXISTS service_account_tokens (
    id            TEXT PRIMARY KEY,
    account_id    TEXT NOT NULL REFERENCES service_accounts(id) ON DELETE CASCADE,
    name          TEXT NOT NULL DEFAULT '',
    prefix        TEXT NOT NULL,
    token_hash    BYTEA NOT NULL CHECK (octet_length(token_hash) = 32),
    created_by    TEXT NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    expires_at    TIMESTAMPTZ NOT NULL,
    last_used_at  TIMESTAMPTZ,
    revoked_at    TIMESTAMPTZ,
    revoked_by    TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS service_account_tokens_hash_uidx ON service_account_tokens (token_hash);
CREATE INDEX IF NOT EXISTS service_account_tokens_account_idx ON service_account_tokens (account_id, created_at DESC);

CREATE TABLE IF NOT EXISTS service_account_assignments (
    target_kind   TEXT NOT NULL CHECK (target_kind IN ('factory', 'automation')),
    target_id     TEXT NOT NULL,
    account_id    TEXT NOT NULL REFERENCES service_accounts(id) ON DELETE CASCADE,
    assigned_by   TEXT NOT NULL,
    assigned_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (target_kind, target_id)
);
CREATE INDEX IF NOT EXISTS service_account_assignments_account_idx ON service_account_assignments (account_id);
