-- 0057_agent_task_sessions_context_delta.sql
-- Wave Mem-2: Persistent agent_task_sessions with Adapter-Aware Compaction
-- Rotation and sha256 Task Context Ownership delta hashes.
-- Up-only and idempotent.

CREATE TABLE IF NOT EXISTS agent_task_sessions (
    id                      TEXT PRIMARY KEY,
    workspace_id            TEXT NOT NULL,
    agent_id                TEXT NOT NULL,
    adapter_type            TEXT NOT NULL,
    task_key                TEXT NOT NULL,
    session_display_id      TEXT NOT NULL DEFAULT '',
    last_run_id             TEXT NOT NULL DEFAULT '',
    run_count               INT NOT NULL DEFAULT 0,
    cumulative_input_tokens BIGINT NOT NULL DEFAULT 0,
    context_hashes          JSONB NOT NULL DEFAULT '{}'::jsonb,
    rotated_at              TIMESTAMPTZ,
    created_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at              TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, agent_id, adapter_type, task_key)
);

CREATE INDEX IF NOT EXISTS agent_task_sessions_ws_updated_idx
    ON agent_task_sessions (workspace_id, updated_at DESC);
