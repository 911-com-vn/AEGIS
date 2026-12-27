-- Migration 0045: Task Watchdog + stop_fingerprint + origin_kind (Paperclip Wave 2)
-- Up-only (R7). Adds opt-in per-work-item watchdog configuration and review origin
-- tracking so watchdog review runs can never trigger recursive self-scans.

ALTER TABLE work_items
  ADD COLUMN IF NOT EXISTS origin_kind TEXT NOT NULL DEFAULT 'user',
  ADD COLUMN IF NOT EXISTS origin_work_item_id TEXT;

CREATE INDEX IF NOT EXISTS idx_work_items_origin_kind
  ON work_items (origin_kind)
  WHERE origin_kind <> 'user';

CREATE TABLE IF NOT EXISTS work_item_watchdogs (
  id                        TEXT PRIMARY KEY,
  workspace_id              TEXT NOT NULL,
  factory_id                TEXT NOT NULL,
  work_item_id              TEXT NOT NULL UNIQUE REFERENCES work_items(id) ON DELETE CASCADE,
  watchdog_worker           TEXT NOT NULL,
  instructions              TEXT,
  enabled                   BOOLEAN NOT NULL DEFAULT TRUE,
  last_reviewed_fingerprint TEXT,
  last_review_run_id        TEXT,
  last_reviewed_at          TIMESTAMPTZ,
  created_by                TEXT NOT NULL,
  created_at                TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at                TIMESTAMPTZ NOT NULL DEFAULT now(),
  disabled_at               TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_work_item_watchdogs_active
  ON work_item_watchdogs (workspace_id, enabled)
  WHERE enabled = TRUE;
