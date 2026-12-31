-- 0082_automation_safety_guards.sql — WS2: Runaway automation safety guards
-- Adds consecutive failure tracking, auto-pause metadata, and per-automation
-- hourly fire caps. Up-only, safe defaults, preserves all existing rows.

ALTER TABLE automations
    ADD COLUMN IF NOT EXISTS consecutive_failures INT NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS auto_paused_reason TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS auto_paused_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS max_fires_per_hour INT NOT NULL DEFAULT 0;

CREATE INDEX IF NOT EXISTS idx_automations_auto_paused
    ON automations (auto_paused_at DESC)
    WHERE auto_paused_reason <> '';
