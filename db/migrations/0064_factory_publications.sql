-- 0064_factory_publications.sql
-- The change of a finished work item, on its way to a draft pull request, and
-- the outcome of that pull request. Up-only.

CREATE TABLE IF NOT EXISTS factory_publications (
    work_item_id   TEXT        PRIMARY KEY,
    workspace_id   TEXT        NOT NULL,
    factory_id     TEXT        NOT NULL,
    repo           TEXT        NOT NULL,                 -- owner/name
    base_branch    TEXT        NOT NULL,
    branch         TEXT        NOT NULL,                 -- aegis/wi_...
    stage          TEXT        NOT NULL,                 -- the stage that was verified, and that revises
    run_id         TEXT        NOT NULL,
    base_sha       TEXT        NOT NULL,
    commit_sha     TEXT        NOT NULL,                 -- the harness commit on the node
    tree_sha       TEXT        NOT NULL,
    card           JSONB       NOT NULL DEFAULT '{}'::jsonb,
    forbidden      JSONB       NOT NULL DEFAULT '[]'::jsonb,
    state          TEXT        NOT NULL DEFAULT 'pending'
                   CHECK (state IN ('pending', 'open', 'revising', 'merged', 'closed', 'failed')),
    attempts       INT         NOT NULL DEFAULT 0,
    next_at        TIMESTAMPTZ NOT NULL DEFAULT NOW(),   -- when to look at it again
    last_error     TEXT        NOT NULL DEFAULT '',
    head_sha       TEXT        NOT NULL DEFAULT '',      -- the commit on GitHub
    pr_number      INT         NOT NULL DEFAULT 0,
    pr_url         TEXT        NOT NULL DEFAULT '',
    merge_sha      TEXT        NOT NULL DEFAULT '',
    ci_state       TEXT        NOT NULL DEFAULT '',      -- '', pending, success, failure
    revisions      INT         NOT NULL DEFAULT 0,       -- times it went back to the agent
    closes         INT         NOT NULL DEFAULT 0,       -- the issue that asked for it
    seen_review_id BIGINT      NOT NULL DEFAULT 0,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS factory_publications_due_idx
    ON factory_publications (next_at) WHERE state IN ('pending', 'open', 'revising');
CREATE INDEX IF NOT EXISTS factory_publications_factory_idx
    ON factory_publications (factory_id, created_at DESC);

-- Who may give a factory work and review it, and what it may use per day.
-- No row means the defaults: nobody from outside AEGIS, and no daily limit.
CREATE TABLE IF NOT EXISTS factory_autonomy_settings (
    factory_id        TEXT          PRIMARY KEY,
    workspace_id      TEXT          NOT NULL,
    assigners         JSONB         NOT NULL DEFAULT '[]'::jsonb,  -- GitHub logins
    reviewers         JSONB         NOT NULL DEFAULT '[]'::jsonb,  -- GitHub logins
    daily_limit_usd   NUMERIC(10,2) NOT NULL DEFAULT 0 CHECK (daily_limit_usd >= 0),
    max_open_prs      INT           NOT NULL DEFAULT 5 CHECK (max_open_prs BETWEEN 1 AND 50),
    updated_by        TEXT          NOT NULL DEFAULT '',
    updated_at        TIMESTAMPTZ   NOT NULL DEFAULT NOW()
);
