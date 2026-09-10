-- F12 D9: knowledge-base lifecycle columns.
-- Adds behavioural signals (recalled/endorsed counts) and a partial index for
-- prune scans.
--
-- Runner: db/migrations/run.sh (the path this header used to name,
-- migrations/run.sh, never existed; that directory held a conflicting
-- knowledge_records definition and is now retired — see
-- db/migrations/retired/0004_knowledge_records.sql).

-- NOTE on `confidence`: db/migrations/0009_knowledge_records.sql already
-- creates it as `DOUBLE PRECISION NOT NULL DEFAULT 1.0`. This migration used to
-- redeclare it as `REAL NOT NULL DEFAULT 0.5` in the same ADD COLUMN list,
-- which ADD COLUMN IF NOT EXISTS silently skipped — verified on a freshly
-- migrated database:
--
--     NOTICE:  column "confidence" of relation "knowledge_records" already
--              exists, skipping
--
-- so the declared type and default never took effect and the line only misled
-- readers into believing rows start at 0.5. 0009 owns the column; this
-- migration owns the lifecycle signals, and the prune threshold below is an
-- index predicate, not a default.
ALTER TABLE knowledge_records
  ADD COLUMN IF NOT EXISTS recalled_count   INT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS endorsed_count   INT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS last_recalled_at TIMESTAMPTZ;

-- Partial index for prune scans: low-confidence, long-unrecalled rows.
-- The 0.5 cut-off is the prune policy; rows arrive with 0009's default of 1.0,
-- so a row becomes prunable only once something lowers its confidence.
CREATE INDEX IF NOT EXISTS knowledge_records_prune_idx
  ON knowledge_records (confidence, last_recalled_at)
  WHERE confidence < 0.5;
