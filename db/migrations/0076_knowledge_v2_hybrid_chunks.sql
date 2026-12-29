-- 0076_knowledge_v2_hybrid_chunks.sql — Dify Wave D2 (DF-06..DF-09, up-only, R7).
-- Upgrades Knowledge Plane on existing PostgreSQL (pgvector 1536 + tsvector + GIN).

BEGIN;

-- DF-06: Hybrid retrieval (FTS tsvector) + JSONB metadata on knowledge_records.
ALTER TABLE knowledge_records
    ADD COLUMN IF NOT EXISTS doc_id TEXT,
    ADD COLUMN IF NOT EXISTS doc_hash TEXT,
    ADD COLUMN IF NOT EXISTS title TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    ADD COLUMN IF NOT EXISTS fts tsvector
        GENERATED ALWAYS AS (to_tsvector('simple', coalesce(title, '') || ' ' || body)) STORED;

CREATE INDEX IF NOT EXISTS knowledge_records_fts_gin ON knowledge_records USING GIN (fts);
CREATE INDEX IF NOT EXISTS knowledge_records_meta_gin ON knowledge_records USING GIN (metadata);
CREATE INDEX IF NOT EXISTS knowledge_records_ws_doc_idx ON knowledge_records (workspace_id, doc_id);

-- DF-07: Parent-Child & QA hierarchical document storage.
CREATE TABLE IF NOT EXISTS knowledge_documents (
    id              TEXT PRIMARY KEY,
    workspace_id    TEXT NOT NULL,
    vault           TEXT NOT NULL CHECK (vault IN ('chat','skill','wiki','codegraph')),
    title           TEXT NOT NULL,
    source          TEXT NOT NULL,
    doc_hash        TEXT NOT NULL,
    content         TEXT NOT NULL,
    metadata        JSONB NOT NULL DEFAULT '{}'::jsonb,
    authz_revision  BIGINT NOT NULL DEFAULT 1,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, vault, doc_hash)
);
CREATE INDEX IF NOT EXISTS knowledge_documents_ws_updated_idx
    ON knowledge_documents (workspace_id, updated_at DESC, id DESC);

CREATE TABLE IF NOT EXISTS knowledge_chunks (
    id              TEXT PRIMARY KEY,
    workspace_id    TEXT NOT NULL,
    document_id     TEXT NOT NULL REFERENCES knowledge_documents(id) ON DELETE CASCADE,
    parent_chunk_id TEXT REFERENCES knowledge_chunks(id) ON DELETE CASCADE,
    chunk_kind      TEXT NOT NULL CHECK (chunk_kind IN ('parent','child','qa')),
    ordinal         INT NOT NULL,
    heading_path    TEXT NOT NULL DEFAULT '',
    body            TEXT NOT NULL,
    embedding       vector(1536),
    token_count     INT NOT NULL DEFAULT 0,
    fts             tsvector GENERATED ALWAYS AS (to_tsvector('simple', body)) STORED,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS knowledge_chunks_doc_ord_idx ON knowledge_chunks (document_id, ordinal);
CREATE INDEX IF NOT EXISTS knowledge_chunks_ws_kind_idx ON knowledge_chunks (workspace_id, chunk_kind);
CREATE INDEX IF NOT EXISTS knowledge_chunks_fts_gin ON knowledge_chunks USING GIN (fts);
CREATE INDEX IF NOT EXISTS knowledge_chunks_embedding_idx
    ON knowledge_chunks USING hnsw (embedding vector_cosine_ops)
    WHERE embedding IS NOT NULL;

-- DF-09: Lease-driven lifecycle outbox saga for provision/reindex/delete/revoke.
CREATE TABLE IF NOT EXISTS knowledge_lifecycle_outbox (
    id              BIGSERIAL PRIMARY KEY,
    workspace_id    TEXT NOT NULL,
    document_id     TEXT NOT NULL,
    op              TEXT NOT NULL CHECK (op IN ('provision','reindex','delete','revoke')),
    status          TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','running','succeeded','failed')),
    lease_owner     TEXT,
    lease_until     TIMESTAMPTZ,
    attempts        INT NOT NULL DEFAULT 0,
    last_error      TEXT,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS knowledge_lifecycle_pending_idx
    ON knowledge_lifecycle_outbox (status, lease_until, id)
    WHERE status IN ('pending','running');

COMMIT;
