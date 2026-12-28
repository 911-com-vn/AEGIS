-- 0063_perf_factory_quality_indexes.sql
-- Composite hot-path indexes matching PR #86/#87 factory quality queries
-- (workspace_id + factory_id + DESC timestamp) to eliminate full scans/filesorts.

CREATE INDEX IF NOT EXISTS idx_factory_pr_cards_ws_factory_created
    ON factory_pr_cards (workspace_id, factory_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_factory_risk_assessments_ws_factory_created
    ON factory_risk_assessments (workspace_id, factory_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_post_merge_watches_ws_factory_started
    ON factory_post_merge_watches (workspace_id, factory_id, started_at DESC);

CREATE INDEX IF NOT EXISTS idx_factory_pull_requests_ws_factory_opened
    ON factory_pull_requests (workspace_id, factory_id, opened_at DESC);
