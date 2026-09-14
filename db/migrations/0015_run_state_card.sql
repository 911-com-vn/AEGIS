-- 0015_run_state_card.sql
--
-- Card columns the admin console Runs screen renders but run_state did not
-- carry before GET /api/v1/runs existed: lane (fast/slow), prompt_preview
-- (truncated prompt), and created_at (when the gateway first saw the run).
--
-- Idempotent (IF NOT EXISTS + backfill only when null) so an environment that
-- already applied this migration is untouched.

ALTER TABLE run_state
  ADD COLUMN IF NOT EXISTS lane          text,
  ADD COLUMN IF NOT EXISTS prompt_preview text,
  ADD COLUMN IF NOT EXISTS created_at    timestamptz NOT NULL DEFAULT now();

-- Existing rows (created before this migration) get created_at from their
-- last-updated time; a row that is still null keeps nothing but a correct
-- display order because updated_at was already monotonic.
UPDATE run_state SET created_at = updated_at WHERE created_at IS NULL;
