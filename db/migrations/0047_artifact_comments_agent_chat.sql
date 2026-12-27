-- Migration 0047: Inline Document Passage Comments & Standing Agent Chat (Paperclip Wave 5)
-- Up-only (R7). Enables anchored passage annotations on artifacts (injected into
-- subsequent review/rework turns) and persistent 1-1 Agent Chat threads that can
-- hand off structured scope into a Factory Work Item.

CREATE TABLE IF NOT EXISTS artifact_comments (
  id           TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL,
  artifact_id  TEXT NOT NULL,
  work_item_id TEXT,
  anchor_quote TEXT NOT NULL,
  anchor_start INT,
  anchor_end   INT,
  body         TEXT NOT NULL,
  author_id    TEXT NOT NULL,
  author_kind  TEXT NOT NULL DEFAULT 'human',
  resolved     BOOLEAN NOT NULL DEFAULT FALSE,
  resolved_by  TEXT,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_artifact_comments_artifact
  ON artifact_comments (artifact_id, created_at ASC);

CREATE INDEX IF NOT EXISTS idx_artifact_comments_wi_open
  ON artifact_comments (work_item_id)
  WHERE resolved = FALSE;

CREATE TABLE IF NOT EXISTS agent_chat_threads (
  id                  TEXT PRIMARY KEY,
  workspace_id        TEXT NOT NULL,
  factory_id          TEXT NOT NULL,
  worker_name         TEXT NOT NULL DEFAULT 'foreman',
  title               TEXT NOT NULL,
  created_by          TEXT NOT NULL,
  linked_work_item_id TEXT,
  status              TEXT NOT NULL DEFAULT 'open',
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_agent_chat_threads_factory
  ON agent_chat_threads (factory_id, updated_at DESC);

CREATE TABLE IF NOT EXISTS agent_chat_messages (
  id          TEXT PRIMARY KEY,
  thread_id   TEXT NOT NULL REFERENCES agent_chat_threads(id) ON DELETE CASCADE,
  author_id   TEXT NOT NULL,
  author_kind TEXT NOT NULL DEFAULT 'human',
  body        TEXT NOT NULL,
  run_id      TEXT,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_agent_chat_messages_thread
  ON agent_chat_messages (thread_id, created_at ASC);
