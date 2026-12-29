-- 0067_ignored_instructions_index.sql — AG-04: the console asks every few
-- seconds for the instructions that factory workers reported and ignored.
CREATE INDEX IF NOT EXISTS work_item_events_ignored_instructions_idx
    ON work_item_events (occurred_at DESC)
    WHERE type = 'stage.ignored_instructions';
