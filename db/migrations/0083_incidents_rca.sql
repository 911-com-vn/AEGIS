-- 0083_incidents_rca.sql — Unified Observability Incidents & Root-Cause Attribution (Issue #217, up-only, R7).

CREATE TABLE IF NOT EXISTS system_incidents (
    id                  TEXT PRIMARY KEY,
    workspace_id        TEXT NOT NULL DEFAULT 'ws_default',
    fingerprint         TEXT NOT NULL UNIQUE,
    severity            TEXT NOT NULL CHECK (severity IN ('warn', 'critical')),
    status              TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'acked', 'resolved')),
    root_cause_layer    TEXT NOT NULL CHECK (root_cause_layer IN ('infra', 'provider', 'policy', 'code', 'unknown')),
    title               TEXT NOT NULL,
    root_cause_summary  TEXT NOT NULL,
    suggested_action    TEXT NOT NULL DEFAULT '',
    node_id             TEXT NOT NULL DEFAULT '',
    run_id              TEXT NOT NULL DEFAULT '',
    work_item_id        TEXT NOT NULL DEFAULT '',
    confidence          DOUBLE PRECISION NOT NULL DEFAULT 0.0,
    evidence_json       JSONB NOT NULL DEFAULT '[]'::jsonb,
    occurrence_count    INT NOT NULL DEFAULT 1,
    first_seen_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    last_seen_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    resolved_at         TIMESTAMPTZ,
    notified_at         TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS system_incidents_status_sev_idx
    ON system_incidents (status, severity, last_seen_at DESC);

CREATE INDEX IF NOT EXISTS system_incidents_node_status_idx
    ON system_incidents (node_id, status)
    WHERE node_id <> '';
