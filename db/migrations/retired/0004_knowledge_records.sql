-- db/migrations/retired/0004_knowledge_records.sql
--
-- RETIRED — DO NOT APPLY. Kept only so the history is legible.
--
-- This file (originally migrations/0004_knowledge_records.sql) was the F10
-- knowledge schema. The SAME table was later redefined, incompatibly, by
-- db/migrations/0009_knowledge_records.sql:
--
--   this file                       db/migrations/0009
--   ------------------------------  ----------------------------------------
--   fact, source_type, source_id,   body, vault, source, token_count,
--   observed_at                     created_at
--   UNIQUE(source_type,source_id,fact)
--
-- Both statements are CREATE TABLE IF NOT EXISTS, so whichever ran FIRST won
-- and the other no-opped silently. Because 0004 sorts before every file in
-- db/migrations/, a runner that scanned both directories would create the
-- WRONG schema and then fail:
--
--   $ psql -f db/migrations/0009_knowledge_records.sql
--   ERROR:  column "vault" does not exist
--   $ SELECT body, vault, source, confidence, token_count FROM knowledge_records;
--   ERROR:  column "body" does not exist
--
-- internal/knowledge/pg.go reads body/vault/source/confidence/token_count, so
-- that ordering broke the whole Knowledge Plane. The retained definition is
-- the one in db/migrations/0009_knowledge_records.sql (+ 0011 for the
-- lifecycle columns).
--
-- F10 spec §F10.3 deliverable, superseded. See db/migrations/README.md.

CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS knowledge_records (
  id            BIGSERIAL PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  fact          TEXT NOT NULL,
  embedding     vector(1536),
  confidence    REAL NOT NULL DEFAULT 0.5,
  source_type   TEXT NOT NULL,
  source_id     TEXT NOT NULL,
  observed_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (source_type, source_id, fact)
);

-- Workspace + recency index for the canonical query path
-- (most reads are workspace-scoped and time-bounded).
CREATE INDEX IF NOT EXISTS knowledge_records_workspace_idx
  ON knowledge_records (workspace_id, observed_at DESC);

-- HNSW vector index for cosine-similarity nearest-neighbor lookups.
-- HNSW with m=16, ef_construction=64 is the spec's default; tune per
-- workload once we have F10.1+ pilot data.
CREATE INDEX IF NOT EXISTS knowledge_records_embedding_hnsw_idx
  ON knowledge_records USING hnsw (embedding vector_cosine_ops)
  WITH (m = 16, ef_construction = 64);
