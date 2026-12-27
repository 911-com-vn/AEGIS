-- 0044_stage_runs_branch.sql — F16-Δ15 Best-of-N Tournament & Parallel Stages branch slot.
-- Up-only additive DDL (R7 compliant; aligns with 2026-12-26-aegis-parallel-stages-design.md §5).

ALTER TABLE stage_runs
    ADD COLUMN IF NOT EXISTS branch TEXT NOT NULL DEFAULT '';

DROP INDEX IF EXISTS stage_runs_one_live_uq;

CREATE UNIQUE INDEX IF NOT EXISTS stage_runs_one_live_uq
    ON stage_runs (work_item_id, branch)
    WHERE state IN ('queued', 'running');
