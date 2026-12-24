-- 0025_ui_system_next_100.sql — Up-only DDL for System Waves C-E (R7-compliant).

BEGIN;

CREATE TABLE IF NOT EXISTS relay_fences (
    node_id         TEXT PRIMARY KEY,
    gateway_id      TEXT NOT NULL,
    fence_token     BIGINT NOT NULL DEFAULT 1,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS retention_policies (
    table_name      TEXT PRIMARY KEY,
    ttl_hours       INT NOT NULL CHECK (ttl_hours > 0),
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS node_machine_metrics (
    id              BIGSERIAL PRIMARY KEY,
    node_id         TEXT NOT NULL,
    cpu_pct         DOUBLE PRECISION NOT NULL DEFAULT 0,
    ram_used_pct    DOUBLE PRECISION NOT NULL DEFAULT 0,
    disk_free_bytes BIGINT NOT NULL DEFAULT 0,
    recorded_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS node_machine_metrics_node_idx ON node_machine_metrics (node_id, recorded_at DESC);

COMMIT;
