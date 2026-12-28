-- 0059_perf_hotpath_indexes.sql
-- Up-only hot-path indexes (R7: 0005-0058 untouched):
-- auth_event_journal reads/pruning, run_state.ListAll(), capabilities.ListBySubject,
-- and node_machine_metrics global ORDER BY / retention pruning.

CREATE INDEX IF NOT EXISTS idx_auth_event_journal_created_at
    ON auth_event_journal (created_at DESC);

CREATE INDEX IF NOT EXISTS idx_run_state_updated_at_run_id
    ON run_state (updated_at DESC, run_id ASC);

CREATE INDEX IF NOT EXISTS idx_capabilities_subject_created_at
    ON capabilities (subject_id, created_at DESC);

CREATE INDEX IF NOT EXISTS idx_node_machine_metrics_recorded_at
    ON node_machine_metrics (recorded_at DESC);
