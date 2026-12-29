-- 0081_work_item_moves.sql
-- AG-13 / AG-14: a work item can go on at another node when its own is lost.
-- Up-only, idempotent.

-- The number goes up with each move. Nodes send it back with their results.
ALTER TABLE work_item_nodes ADD COLUMN IF NOT EXISTS generation BIGINT NOT NULL DEFAULT 1;
-- What the last run needed of its node, to find another one that fits.
ALTER TABLE work_item_nodes ADD COLUMN IF NOT EXISTS labels TEXT[] NOT NULL DEFAULT '{}';
ALTER TABLE work_item_nodes ADD COLUMN IF NOT EXISTS engine TEXT NOT NULL DEFAULT '';
-- Why the item stays although its node is away. Told once.
ALTER TABLE work_item_nodes ADD COLUMN IF NOT EXISTS stays_because TEXT NOT NULL DEFAULT '';

-- When a gateway last saw a node. The registry of a gateway is in memory and
-- forgets this with a restart.
CREATE TABLE IF NOT EXISTS node_presence (
    node_id  TEXT        PRIMARY KEY,
    seen_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- The files of a work item after a stage. The archive itself is in the artifact
-- store under its SHA-256. No foreign key: the row is needed to remove it.
CREATE TABLE IF NOT EXISTS work_item_checkpoints (
    stage_run_id  TEXT        PRIMARY KEY,
    work_item_id  TEXT        NOT NULL,
    node_id       TEXT        NOT NULL,
    repository    TEXT        NOT NULL,
    base_sha      TEXT        NOT NULL DEFAULT '',
    commit_sha    TEXT        NOT NULL DEFAULT '',
    tree_sha      TEXT        NOT NULL DEFAULT '',
    state         TEXT        NOT NULL CHECK (state IN ('pending', 'stored', 'refused')),
    reason        TEXT        NOT NULL DEFAULT '',
    sha256        TEXT        NOT NULL DEFAULT '',
    size_bytes    BIGINT      NOT NULL DEFAULT 0,
    attempts      INT         NOT NULL DEFAULT 0,
    next_try_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS work_item_checkpoints_item_idx ON work_item_checkpoints (work_item_id, created_at);
CREATE INDEX IF NOT EXISTS work_item_checkpoints_pending_idx ON work_item_checkpoints (next_try_at) WHERE state = 'pending';

-- Runs that a node was told to stop. The row is there before the node is told,
-- and is finished when the node says that nothing of the run is left.
CREATE TABLE IF NOT EXISTS run_stops (
    run_id        TEXT        PRIMARY KEY,
    workspace_id  TEXT        NOT NULL,
    node_id       TEXT        NOT NULL,
    work_item_id  TEXT        NOT NULL DEFAULT '',   -- set when the item moved away: drop its checkout
    generation    BIGINT      NOT NULL DEFAULT 0,
    began_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    next_ask_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    finished_at   TIMESTAMPTZ,
    outcome       TEXT        NOT NULL DEFAULT ''    -- gone | node_never_returned
);
CREATE INDEX IF NOT EXISTS run_stops_open_idx ON run_stops (next_ask_at) WHERE finished_at IS NULL;
