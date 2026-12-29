-- 0073_run_log.sql
-- Whole results of gateway tools, and the text of run events, so that an agent
-- can go back to what a preview or a summary left out. Both are removed by the
-- retention job (default 7 days). Up-only, idempotent.

CREATE TABLE IF NOT EXISTS tool_results (
    id            TEXT        PRIMARY KEY,
    workspace_id  TEXT        NOT NULL,
    run_id        TEXT        NOT NULL DEFAULT '',   -- '' when the caller was not in a run
    principal_id  TEXT        NOT NULL,
    tool          TEXT        NOT NULL,
    content       BYTEA       NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS tool_results_owner_idx ON tool_results (run_id, principal_id);
CREATE INDEX IF NOT EXISTS tool_results_created_idx ON tool_results (created_at);

CREATE TABLE IF NOT EXISTS run_events (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    run_id      TEXT        NOT NULL,
    event_id    TEXT        NOT NULL,
    seq         BIGINT      NOT NULL,
    type        TEXT        NOT NULL,
    streamed    BOOLEAN     NOT NULL,                -- text cut at any point, goes on in the next event
    text        TEXT        NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (run_id, event_id)
);
CREATE INDEX IF NOT EXISTS run_events_order_idx ON run_events (run_id, seq, id);
CREATE INDEX IF NOT EXISTS run_events_created_idx ON run_events (created_at);

-- How much of the earlier work the stage may see. NULL: started before this
-- migration, so not known.
ALTER TABLE stage_runs ADD COLUMN IF NOT EXISTS context_mode TEXT;

CREATE INDEX IF NOT EXISTS run_state_parent_idx ON run_state (parent_run_id) WHERE parent_run_id IS NOT NULL;
