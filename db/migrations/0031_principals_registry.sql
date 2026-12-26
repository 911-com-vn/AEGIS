-- 0031_principals_registry.sql
-- Persistent principal registry (fixes PRD §7 P1: in-memory principals and
-- lost suspensions on restart) + widens capabilities.risk_class for 'egress'
-- (matching 0029_approval_binding_fields.sql). Up-only and idempotent.

CREATE TABLE IF NOT EXISTS principals (
    principal_id     TEXT PRIMARY KEY,
    kind             TEXT NOT NULL CHECK (kind IN ('human', 'agent')),
    display_name     TEXT NOT NULL DEFAULT '',
    email            TEXT NOT NULL DEFAULT '',
    dept_id          TEXT NOT NULL DEFAULT '',
    workspaces       JSONB NOT NULL DEFAULT '[]'::jsonb,
    flags            JSONB NOT NULL DEFAULT '[]'::jsonb,
    suspended        BOOLEAN NOT NULL DEFAULT FALSE,
    suspended_reason TEXT NOT NULL DEFAULT '',
    suspended_by     TEXT NOT NULL DEFAULT '',
    suspended_at     TIMESTAMPTZ,
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at       TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS principals_kind_suspended_idx ON principals (kind, suspended);

-- Align capabilities.risk_class CHECK constraint with RiskEgress ('egress').
DO $$
DECLARE
    cname TEXT;
BEGIN
    SELECT c.conname INTO cname
      FROM pg_constraint c
      JOIN pg_class t ON t.oid = c.conrelid
     WHERE t.relname = 'capabilities'
       AND c.contype = 'c'
       AND pg_get_constraintdef(c.oid) ILIKE '%risk_class%';
    IF cname IS NOT NULL THEN
        EXECUTE format('ALTER TABLE capabilities DROP CONSTRAINT %I', cname);
    END IF;
    ALTER TABLE capabilities
        ADD CONSTRAINT capabilities_risk_class_check
        CHECK (risk_class IN ('read', 'write.local', 'write.shared', 'egress', 'destructive'));
END
$$;
