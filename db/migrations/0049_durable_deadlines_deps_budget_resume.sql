-- Migration 0049: Durable Continuation Deadlines, Work Item Dependencies & Budget Resume (Paperclip Wave 7)
-- Up-only (R7).

CREATE TABLE IF NOT EXISTS scheduled_deadlines (
  id           TEXT PRIMARY KEY,
  kind         TEXT NOT NULL,
  target_id    TEXT NOT NULL,
  workspace_id TEXT NOT NULL,
  fire_at      TIMESTAMPTZ NOT NULL,
  claimed_by   TEXT,
  claimed_at   TIMESTAMPTZ,
  completed_at TIMESTAMPTZ,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_scheduled_deadlines_pending
  ON scheduled_deadlines (fire_at ASC)
  WHERE completed_at IS NULL;

CREATE TABLE IF NOT EXISTS work_item_dependencies (
  work_item_id  TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
  depends_on_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (work_item_id, depends_on_id),
  CHECK (work_item_id <> depends_on_id)
);

CREATE INDEX IF NOT EXISTS idx_work_item_dependencies_dep
  ON work_item_dependencies (depends_on_id);

ALTER TABLE work_items
  ADD COLUMN IF NOT EXISTS budget_held_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS budget_hold_reason TEXT;
