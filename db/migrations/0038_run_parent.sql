-- 0038_run_parent.sql
-- The run whose agent started this one. NULL for a root run, and for runs from
-- before this migration.

ALTER TABLE run_state ADD COLUMN IF NOT EXISTS parent_run_id TEXT;
