-- 0066_engine_quota.sql
-- Which work items found the usage limit of an engine used up, and until when.
-- An engine counts as out for a whole workspace only while two work items say
-- so; one alone holds only itself. Up-only.

CREATE TABLE IF NOT EXISTS engine_quota_reports (
    work_item_id  TEXT        NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    engine        TEXT        NOT NULL,
    workspace_id  TEXT        NOT NULL,
    out_until     TIMESTAMPTZ NOT NULL,
    reset_known   BOOLEAN     NOT NULL,                 -- false: the provider named no time
    message       TEXT        NOT NULL DEFAULT '',      -- what the provider said
    waits         INT         NOT NULL,                 -- times this item had to wait for the engine
    waited_secs   BIGINT      NOT NULL,                 -- how long in all, which is bounded
    reported_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (work_item_id, engine)
);
CREATE INDEX IF NOT EXISTS engine_quota_reports_workspace_idx ON engine_quota_reports (workspace_id, engine, out_until DESC);
