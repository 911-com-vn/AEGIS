-- F13 automations (spec docs/superpowers/specs/2026-09-15-aegis-f13-automations-design.md).
-- Mutable schedule state (unlike S6 append-only): last_run fields are updated on fire.

CREATE TABLE IF NOT EXISTS automations (
    id              TEXT PRIMARY KEY,
    workspace_id    TEXT NOT NULL,
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    trigger_kind    TEXT NOT NULL CHECK (trigger_kind IN ('interval','webhook','event')),
    interval_seconds INT NOT NULL DEFAULT 0,
    task_template   JSONB NOT NULL,
    last_run_id     TEXT,
    last_occurrence TEXT,
    last_fired_at   TIMESTAMPTZ,
    created_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS automations_enabled_idx ON automations (enabled, workspace_id);
