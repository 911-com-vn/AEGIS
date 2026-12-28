-- 0058_memory_hardening_constraints.sql
-- Hardening follow-up for 0056/0057 (R7 up-only):
-- 1. Enforce non-negative run_count & cumulative_input_tokens on agent_task_sessions (P0-3).
-- 2. Drop redundant memory_bindings_ws_idx (duplicates UNIQUE constraint) (P2-2).
-- 3. Add partial composite index matching active ListEntries sort order (P2-2).

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_constraint WHERE conname = 'agent_task_sessions_nonneg_counters_check'
    ) THEN
        ALTER TABLE agent_task_sessions
            ADD CONSTRAINT agent_task_sessions_nonneg_counters_check
            CHECK (run_count >= 0 AND cumulative_input_tokens >= 0);
    END IF;
END
$$;

DROP INDEX IF EXISTS memory_bindings_ws_idx;

CREATE INDEX IF NOT EXISTS memory_entries_active_rank_idx
    ON memory_entries (workspace_id, locked DESC, user_saved DESC, last_used_at DESC)
    WHERE archived = FALSE;
