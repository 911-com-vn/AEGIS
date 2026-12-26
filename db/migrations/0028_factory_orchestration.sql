-- 0028_factory_orchestration.sql — factory orchestration fixes (F16).

-- A foreman turn records which stage run it is judging, so a gate it opens or
-- skips is attached to that run and not to the turn itself.
ALTER TABLE stage_runs ADD COLUMN IF NOT EXISTS subject_stage_run_id TEXT;

-- Branch claims survive a restart and belong to the work item, not to one run.
CREATE TABLE IF NOT EXISTS work_item_branch_claims (
    claim_key    TEXT PRIMARY KEY,
    work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    claimed_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS work_item_branch_claims_wi_idx ON work_item_branch_claims (work_item_id);
