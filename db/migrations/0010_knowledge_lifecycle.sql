-- F12 D9: knowledge-base lifecycle columns.
-- Adds behavioural signals (recalled/endorsed counts) and a partial index
-- for prune scans. Up-only; apply via migrations/run.sh.

ALTER TABLE knowledge_records
  ADD COLUMN IF NOT EXISTS confidence      REAL NOT NULL DEFAULT 0.5,
  ADD COLUMN IF NOT EXISTS recalled_count  INT  NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS endorsed_count  INT  NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS last_recalled_at TIMESTAMPTZ;

-- Partial index for prune scans: low-confidence, long-unrecalled rows.
CREATE INDEX IF NOT EXISTS knowledge_records_prune_idx
  ON knowledge_records (confidence, last_recalled_at)
  WHERE confidence < 0.5;
