-- F15: factories + factory_definitions. Up-only, 1 transaction; never edit shipped migrations (R7).
-- Defense-in-depth (security finding F7): triggers block UPDATE, DELETE, and TRUNCATE on
-- factory_definitions. Production deployments should also run:
--   REVOKE UPDATE, DELETE, TRUNCATE ON factory_definitions FROM <runtime_role>;
-- (no new privileges are granted by this migration).

CREATE TABLE IF NOT EXISTS factories (
    id               TEXT PRIMARY KEY CHECK (id ~ '^fac_[0-9A-HJKMNP-TV-Z]{26}$'),
    workspace_id     TEXT NOT NULL,
    name             TEXT NOT NULL CHECK (char_length(name) BETWEEN 1 AND 120),
    alias            TEXT NOT NULL CHECK (alias ~ '^[a-z0-9][a-z0-9_-]{1,47}$'),
    description      TEXT,
    source           TEXT NOT NULL CHECK (source IN ('managed','git')),
    sync_mode        TEXT NOT NULL DEFAULT 'manual' CHECK (sync_mode IN ('manual','on_merge')),
    git_repo         TEXT CHECK (git_repo IS NULL OR git_repo ~ '^github\.com:[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+$'),
    git_ref          TEXT NOT NULL DEFAULT 'main',
    git_path         TEXT NOT NULL DEFAULT '',
    definition_id    TEXT,
    last_sync_at     TIMESTAMPTZ,
    last_sync_commit CHAR(40),
    last_sync_error  TEXT,
    created_by       TEXT NOT NULL,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT factories_git_chk  CHECK ((source = 'git') = (git_repo IS NOT NULL)),
    CONSTRAINT factories_sync_chk CHECK (source = 'git' OR sync_mode = 'manual')
);

CREATE UNIQUE INDEX IF NOT EXISTS factories_workspace_alias_uidx ON factories (workspace_id, alias);
CREATE INDEX IF NOT EXISTS factories_workspace_created_idx ON factories (workspace_id, created_at DESC);

CREATE TABLE IF NOT EXISTS factory_definitions (
    id                   TEXT PRIMARY KEY CHECK (id ~ '^fdef_[0-9A-HJKMNP-TV-Z]{26}$'),
    factory_id           TEXT NOT NULL REFERENCES factories(id) ON DELETE RESTRICT,
    workspace_id         TEXT NOT NULL,
    seq                  BIGINT NOT NULL CHECK (seq > 0),
    sha256               CHAR(64) NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    schema_version       TEXT NOT NULL,
    validator_version    TEXT NOT NULL,
    origin               TEXT NOT NULL CHECK (origin IN ('managed','git','rollback')),
    git_commit           CHAR(40) CHECK (git_commit IS NULL OR git_commit ~ '^[0-9a-f]{40}$'),
    git_ref              TEXT,
    parent_definition_id TEXT REFERENCES factory_definitions(id),
    files                JSONB NOT NULL CHECK (jsonb_typeof(files) = 'array'),
    summary              JSONB NOT NULL CHECK (jsonb_typeof(summary) = 'object'),
    applied_by           TEXT NOT NULL,
    applied_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    message              TEXT,
    CONSTRAINT factory_definitions_seq_uidx UNIQUE (factory_id, seq),
    CONSTRAINT factory_definitions_origin_chk CHECK ((origin = 'git') = (git_commit IS NOT NULL))
);

CREATE INDEX IF NOT EXISTS factory_definitions_factory_seq_idx ON factory_definitions (factory_id, seq DESC);
CREATE INDEX IF NOT EXISTS factory_definitions_workspace_sha_idx ON factory_definitions (workspace_id, sha256);

-- Active pointer FK added after factory_definitions exists; deferred so inserts work in one tx.
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'factories_definition_fk'
    ) THEN
        ALTER TABLE factories
            ADD CONSTRAINT factories_definition_fk
            FOREIGN KEY (definition_id)
            REFERENCES factory_definitions(id)
            DEFERRABLE INITIALLY DEFERRED;
    END IF;
END $$;

-- Snapshot immutability: block UPDATE, DELETE, and TRUNCATE (finding F7, pattern audit_ledger 0005).
CREATE OR REPLACE FUNCTION factory_definitions_block_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'factory_definitions is immutable; create a new snapshot';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS factory_definitions_no_update ON factory_definitions;
CREATE TRIGGER factory_definitions_no_update
BEFORE UPDATE ON factory_definitions
FOR EACH ROW EXECUTE FUNCTION factory_definitions_block_mutation();

DROP TRIGGER IF EXISTS factory_definitions_no_delete ON factory_definitions;
CREATE TRIGGER factory_definitions_no_delete
BEFORE DELETE ON factory_definitions
FOR EACH ROW EXECUTE FUNCTION factory_definitions_block_mutation();

DROP TRIGGER IF EXISTS factory_definitions_no_truncate ON factory_definitions;
CREATE TRIGGER factory_definitions_no_truncate
BEFORE TRUNCATE ON factory_definitions
FOR EACH STATEMENT EXECUTE FUNCTION factory_definitions_block_mutation();
