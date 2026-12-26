-- 0041_run_state_ops_columns.sql
-- Operational columns on run_state so the Runs screen and GET /api/v1/runs
-- can show engine, model, node_id, cost_usd, and duration_ms directly without
-- scanning event logs or factory stage_runs.
--
-- NULL means unknown or not yet reported (rows created before this migration,
-- or runs still in flight without a reported cost/duration).

ALTER TABLE run_state
  ADD COLUMN IF NOT EXISTS engine      TEXT,
  ADD COLUMN IF NOT EXISTS model       TEXT,
  ADD COLUMN IF NOT EXISTS node_id     TEXT,
  ADD COLUMN IF NOT EXISTS cost_usd    DOUBLE PRECISION,
  ADD COLUMN IF NOT EXISTS duration_ms BIGINT;

CREATE INDEX IF NOT EXISTS run_state_node_idx
  ON run_state (node_id, updated_at DESC)
  WHERE node_id IS NOT NULL;
