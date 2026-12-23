-- 0023_workspace_apps_workflows.sql — F21 (up-only, 1 transaction, R7).
-- 10 tables per spec §4. No cross-FK to F15-F22 tables; IDs referencing other
-- lanes (work_items, runs, artifacts, automations) are kept as plain text.

BEGIN;

-- 1) 3-Tier Integration Registry (Org -> Workspace -> App/Factory)
CREATE TABLE IF NOT EXISTS org_connections (
    id              TEXT PRIMARY KEY,                 -- conn_<ULID>
    tenant_id       TEXT NOT NULL,
    provider        TEXT NOT NULL,                    -- github|linear|slack|google_sheets|...
    display_name    TEXT NOT NULL,
    auth_kind       TEXT NOT NULL CHECK (auth_kind IN ('oauth2','api_key','webhook_secret','app_install')),
    secret_ref      TEXT NOT NULL,                    -- trỏ vault/env/KMS; KHÔNG lưu plaintext secret
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','expired','revoked','error')),
    last_error      TEXT,
    created_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT org_connections_secret_ref_check CHECK (secret_ref ~ '^(vault:|env:|kms:)')
);
CREATE INDEX IF NOT EXISTS org_connections_tenant_provider_idx ON org_connections (tenant_id, provider, status);

CREATE TABLE IF NOT EXISTS workspace_connections (
    id              TEXT PRIMARY KEY,                 -- wconn_<ULID>
    workspace_id    TEXT NOT NULL,
    connection_id   TEXT NOT NULL REFERENCES org_connections(id) ON DELETE CASCADE,
    alias           TEXT NOT NULL,                    -- tên ngắn dùng trong factory/app
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    granted_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, alias),
    CONSTRAINT workspace_connections_alias_check CHECK (alias ~ '^[a-z][a-z0-9_]{0,63}$')
);
CREATE INDEX IF NOT EXISTS workspace_connections_ws_idx ON workspace_connections (workspace_id, enabled);

-- 2) Workspace Dynamic Database (opt-in per workspace)
CREATE TABLE IF NOT EXISTS ws_tables (
    id              TEXT PRIMARY KEY,                 -- wtbl_<ULID>
    workspace_id    TEXT NOT NULL,
    slug            TEXT NOT NULL,                    -- ^[a-z][a-z0-9_]{0,63}$
    display_name    TEXT NOT NULL,
    schema_version  INT NOT NULL DEFAULT 1 CHECK (schema_version >= 1),
    access_policy   JSONB NOT NULL DEFAULT '{}'::jsonb, -- role/field-level rules
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, slug),
    CONSTRAINT ws_tables_slug_check CHECK (slug ~ '^[a-z][a-z0-9_]{0,63}$')
);
CREATE INDEX IF NOT EXISTS ws_tables_ws_idx ON ws_tables (workspace_id, created_at DESC);

CREATE TABLE IF NOT EXISTS ws_fields (
    id              TEXT PRIMARY KEY,                 -- wfld_<ULID>
    table_id        TEXT NOT NULL REFERENCES ws_tables(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    field_type      TEXT NOT NULL CHECK (field_type IN ('text','number','boolean','date','select','link','lookup','rollup','formula','user','auto_id','file','ai_autofill')),
    config          JSONB NOT NULL DEFAULT '{}'::jsonb, -- options, link/lookup/rollup/formula expr, auto_id prefix, ai_prompt/model(default tier:mini)/auto_run(default false)/trigger_fields
    required        BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE (table_id, name),
    CONSTRAINT ws_fields_name_check CHECK (name ~ '^[a-z][a-z0-9_]{0,63}$')
);
CREATE INDEX IF NOT EXISTS ws_fields_table_idx ON ws_fields (table_id);

CREATE TABLE IF NOT EXISTS ws_records (
    id              TEXT PRIMARY KEY,                 -- wrec_<ULID>
    workspace_id    TEXT NOT NULL,
    table_id        TEXT NOT NULL REFERENCES ws_tables(id) ON DELETE CASCADE,
    data            JSONB NOT NULL DEFAULT '{}'::jsonb,
    version         INT NOT NULL DEFAULT 1 CHECK (version >= 1),
    created_by      TEXT NOT NULL,
    updated_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ws_records_data_gin ON ws_records USING GIN (data);
CREATE INDEX IF NOT EXISTS ws_records_table_updated_idx ON ws_records (table_id, updated_at DESC);
CREATE INDEX IF NOT EXISTS ws_records_ws_table_idx ON ws_records (workspace_id, table_id);

-- Outbox cho trigger db_change (F19) & AI autofill field
CREATE TABLE IF NOT EXISTS ws_change_outbox (
    id              BIGSERIAL PRIMARY KEY,
    workspace_id    TEXT NOT NULL,
    table_id        TEXT NOT NULL,
    table_slug      TEXT NOT NULL,
    record_id       TEXT NOT NULL,
    op              TEXT NOT NULL CHECK (op IN ('insert','update','delete')),
    previous_data   JSONB,
    new_data        JSONB,
    skip_ai_fields  BOOLEAN NOT NULL DEFAULT FALSE,  -- chống vòng lặp AI autofill
    processed_at    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ws_change_outbox_pending_idx ON ws_change_outbox (id) WHERE processed_at IS NULL;
CREATE INDEX IF NOT EXISTS ws_change_outbox_ws_idx ON ws_change_outbox (workspace_id, created_at DESC);

-- Named DB Backups & Safety Snapshots (F21-D9)
CREATE TABLE IF NOT EXISTS ws_db_snapshots (
    id              TEXT PRIMARY KEY,                 -- wbsnap_<ULID>
    workspace_id    TEXT NOT NULL,
    name            TEXT NOT NULL,
    kind            TEXT NOT NULL CHECK (kind IN ('manual','pre_agent_bulk','pre_restore_safety')),
    table_count     INT NOT NULL DEFAULT 0 CHECK (table_count >= 0),
    record_count    INT NOT NULL DEFAULT 0 CHECK (record_count >= 0),
    storage_key     TEXT NOT NULL,                    -- blob JSONL/zstd trong BlobStore
    created_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ws_db_snapshots_ws_idx ON ws_db_snapshots (workspace_id, created_at DESC);

-- 3) Outbound Webhook Subscriptions (n8n / Make / Zapier / ERP)
CREATE TABLE IF NOT EXISTS outbound_webhooks (
    id              TEXT PRIMARY KEY,                 -- owh_<ULID>
    workspace_id    TEXT NOT NULL,
    target_url      TEXT NOT NULL,                    -- chỉ https://; chống SSRF ở tầng guard
    event_types     TEXT[] NOT NULL,                  -- vd: work_item.completed, db.record.updated
    secret_ref      TEXT NOT NULL,                    -- dùng ký X-AEGIS-Signature: v1=
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    created_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT outbound_webhooks_target_https_check CHECK (target_url LIKE 'https://%'),
    CONSTRAINT outbound_webhooks_secret_ref_check CHECK (secret_ref ~ '^(vault:|env:|kms:)'),
    CONSTRAINT outbound_webhooks_events_check CHECK (array_length(event_types, 1) >= 1)
);
CREATE INDEX IF NOT EXISTS outbound_webhooks_ws_idx ON outbound_webhooks (workspace_id, enabled);

-- 4) Workspace Security Scans & Findings
CREATE TABLE IF NOT EXISTS workspace_security_scans (
    id              TEXT PRIMARY KEY,                 -- sscan_<ULID>
    workspace_id    TEXT NOT NULL,
    factory_id      TEXT,
    run_id          TEXT,                             -- run_ readonly worker
    status          TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','completed','failed')),
    profile         TEXT NOT NULL DEFAULT 'readonly' CHECK (profile = 'readonly'),
    counts          JSONB NOT NULL DEFAULT '{}'::jsonb, -- {critical,high,medium,low,ignored}
    started_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at    TIMESTAMPTZ
);
CREATE INDEX IF NOT EXISTS workspace_security_scans_ws_idx ON workspace_security_scans (workspace_id, created_at DESC);

CREATE TABLE IF NOT EXISTS security_findings (
    id               TEXT PRIMARY KEY,                -- sfind_<ULID>
    scan_id          TEXT NOT NULL REFERENCES workspace_security_scans(id) ON DELETE CASCADE,
    workspace_id     TEXT NOT NULL,
    severity         TEXT NOT NULL CHECK (severity IN ('critical','high','medium','low')),
    rule_id          TEXT NOT NULL,
    title            TEXT NOT NULL,
    description      TEXT NOT NULL,
    file_path        TEXT,
    line_no          INT CHECK (line_no IS NULL OR line_no >= 1),
    status           TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','fixing','fixed','ignored')),
    fix_work_item_id TEXT,                            -- wi_ khi bấm Fix
    ignore_reason    TEXT,
    updated_by       TEXT,
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    CONSTRAINT security_findings_ignore_reason_check CHECK (status <> 'ignored' OR (ignore_reason IS NOT NULL AND length(trim(ignore_reason)) > 0))
);
CREATE INDEX IF NOT EXISTS security_findings_ws_status_idx ON security_findings (workspace_id, status, severity);
CREATE INDEX IF NOT EXISTS security_findings_scan_idx ON security_findings (scan_id);

COMMIT;
