-- 0069_factory_proposals.sql
-- Work that a factory found by itself is a proposal first: a person accepts it,
-- or the policy of the factory does, within its limits. A proposal is no work
-- item, so nothing can run before that. Up-only.

CREATE TABLE IF NOT EXISTS factory_proposals (
    id            TEXT        PRIMARY KEY,
    workspace_id  TEXT        NOT NULL,
    factory_id    TEXT        NOT NULL,
    origin        TEXT        NOT NULL,                 -- the same place in the code has the same origin
    source        TEXT        NOT NULL,                 -- the automation that found it
    scan_item_id  TEXT        NOT NULL,
    repo          TEXT        NOT NULL,
    stage         TEXT        NOT NULL,                 -- where the work would start
    title         TEXT        NOT NULL,
    body          TEXT        NOT NULL,
    files         JSONB       NOT NULL,
    evidence      TEXT        NOT NULL,                 -- quotes that the node compared with the repository
    risk          TEXT        NOT NULL CHECK (risk IN ('low', 'medium', 'high')),
    state         TEXT        NOT NULL DEFAULT 'waiting' CHECK (state IN ('waiting', 'accepted', 'refused', 'expired')),
    waiting_for   TEXT        NOT NULL DEFAULT '',      -- why the policy did not accept it
    decided_by    TEXT        NOT NULL DEFAULT '',      -- a person, or 'policy'
    decided_at    TIMESTAMPTZ,
    reason        TEXT        NOT NULL DEFAULT '',
    policy        JSONB,                                -- the policy that accepted it, as it was
    work_item_id  TEXT        NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS factory_proposals_waiting_uq ON factory_proposals (factory_id, origin) WHERE state = 'waiting';
CREATE INDEX IF NOT EXISTS factory_proposals_factory_idx ON factory_proposals (factory_id, state, created_at DESC);

-- No row means that a person accepts each proposal. It is not part of
-- factory_autonomy_settings, because a row there also sends a daily report.
DO $$
BEGIN
    IF to_regclass('factory_acceptance_policies') IS NOT NULL THEN
        RETURN;
    END IF;
    CREATE TABLE factory_acceptance_policies (
        factory_id    TEXT        PRIMARY KEY,
        workspace_id  TEXT        NOT NULL,
        auto          BOOLEAN     NOT NULL,
        sources       JSONB       NOT NULL DEFAULT '[]'::jsonb,  -- automations; empty is all
        paths         JSONB       NOT NULL DEFAULT '[]'::jsonb,  -- globs; empty is all
        max_risk      TEXT        NOT NULL CHECK (max_risk IN ('low', 'medium', 'high')),
        max_open      INT         NOT NULL CHECK (max_open >= 0),   -- 0 is no limit
        max_total     INT         NOT NULL CHECK (max_total >= 0),  -- 0 is no limit
        expires_at    TIMESTAMPTZ,
        accepted      INT         NOT NULL DEFAULT 0,               -- since the policy was saved
        updated_by    TEXT        NOT NULL,
        updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW()
    );
    -- Factories that exist go on as before: their findings start at once.
    INSERT INTO factory_acceptance_policies (factory_id, workspace_id, auto, max_risk, max_open, max_total, updated_by)
    SELECT id, workspace_id, TRUE, 'high', 0, 0, 'migration:0069' FROM factories;
END $$;
