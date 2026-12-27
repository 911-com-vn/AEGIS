-- 0043_factory_ops_controls.sql — F15-Δ1 / F19-Δ5 Overnight Factory kill switch.
-- Up-only additive DDL (R7 compliant; never alters shipped migrations 0005-0042).

ALTER TABLE factories
    ADD COLUMN IF NOT EXISTS paused       BOOLEAN     NOT NULL DEFAULT FALSE,
    ADD COLUMN IF NOT EXISTS paused_at    TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS paused_by    TEXT        NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS pause_reason TEXT        NOT NULL DEFAULT '';

CREATE INDEX IF NOT EXISTS factories_paused_idx
    ON factories (workspace_id, id)
    WHERE paused = TRUE;
