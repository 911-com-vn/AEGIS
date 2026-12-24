-- 0026_ops_runtime_201_300.sql
-- F17-Δ19 (#286, #300): Up-only migration adding agent notification levels
-- and diagnostic bundle audit metadata. Follows R7 (0005–0025 untouched).

CREATE TABLE IF NOT EXISTS agent_notification_levels (
    agent_id   TEXT PRIMARY KEY,
    level      TEXT NOT NULL CHECK (level IN ('all', 'mentions', 'muted')),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS diagnostic_bundle_records (
    bundle_id   TEXT PRIMARY KEY,
    created_by  TEXT NOT NULL,
    byte_size   INTEGER NOT NULL CHECK (byte_size >= 0),
    redacted    BOOLEAN NOT NULL DEFAULT TRUE,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
