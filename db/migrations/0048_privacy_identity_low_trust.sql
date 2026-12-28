-- Migration 0048: Private Work Items, Low-Trust Presets & Run Identity Contexts (Paperclip Wave 6)
-- Up-only (R7). Supports record-level privacy inheritance, low-trust external PR
-- hardening, and per-turn human identity contexts for managed GitHub operations.

ALTER TABLE work_items
  ADD COLUMN IF NOT EXISTS visibility TEXT NOT NULL DEFAULT 'workspace',
  ADD COLUMN IF NOT EXISTS trust_tier TEXT NOT NULL DEFAULT 'standard',
  ADD COLUMN IF NOT EXISTS parent_work_item_id TEXT;

CREATE INDEX IF NOT EXISTS idx_work_items_visibility_private
  ON work_items (workspace_id, visibility)
  WHERE visibility = 'private';

CREATE TABLE IF NOT EXISTS work_item_members (
  work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
  principal_id TEXT NOT NULL,
  role         TEXT NOT NULL DEFAULT 'viewer',
  added_by     TEXT NOT NULL,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (work_item_id, principal_id)
);

CREATE TABLE IF NOT EXISTS run_identity_contexts (
  id                TEXT PRIMARY KEY,
  run_id            TEXT NOT NULL,
  workspace_id      TEXT NOT NULL,
  actor_id          TEXT NOT NULL,
  origin_cause      TEXT NOT NULL DEFAULT 'human_instruction',
  parent_context_id TEXT,
  accepted          BOOLEAN NOT NULL DEFAULT TRUE,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_run_identity_contexts_run
  ON run_identity_contexts (run_id, created_at DESC);
