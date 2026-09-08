CREATE EXTENSION IF NOT EXISTS vector;

CREATE TABLE IF NOT EXISTS knowledge_records (
  id            BIGSERIAL PRIMARY KEY,
  workspace_id  TEXT NOT NULL,
  vault         TEXT NOT NULL CHECK (vault IN ('chat','skill','wiki','codegraph')),
  body          TEXT NOT NULL,
  source        TEXT,
  embedding     vector(1536) NOT NULL,
  confidence    DOUBLE PRECISION NOT NULL DEFAULT 1.0,
  token_count   INT NOT NULL DEFAULT 0,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX knowledge_records_ws_vault_idx
  ON knowledge_records (workspace_id, vault);
CREATE INDEX knowledge_records_embedding_idx
  ON knowledge_records USING hnsw (embedding vector_cosine_ops);
