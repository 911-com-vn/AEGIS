-- Migration 0051: Workspace-Wide Unified Search GIN Indexes (Paperclip Wave 9 #14)
-- Up-only (R7). Adds full-text search indexes across factories, work_items,
-- knowledge_records, and artifact_comments.

CREATE INDEX IF NOT EXISTS idx_fts_factories
  ON factories USING GIN (to_tsvector('simple', coalesce(name, '') || ' ' || coalesce(description, '')));

CREATE INDEX IF NOT EXISTS idx_fts_work_items
  ON work_items USING GIN (to_tsvector('simple', coalesce(title, '') || ' ' || coalesce(body, '')));

CREATE INDEX IF NOT EXISTS idx_fts_knowledge_records
  ON knowledge_records USING GIN (to_tsvector('simple', coalesce(body, '')));

CREATE INDEX IF NOT EXISTS idx_fts_artifact_comments
  ON artifact_comments USING GIN (to_tsvector('simple', coalesce(anchor_quote, '') || ' ' || coalesce(body, '')));
