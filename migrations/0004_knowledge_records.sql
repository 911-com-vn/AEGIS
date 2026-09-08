-- migrations/0004_knowledge_records.sql
-- Up-only migration; applied externally via migrations/run.sh.
-- F10 spec §F10.3 deliverable: pgvector schema for the Knowledge Plane.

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
