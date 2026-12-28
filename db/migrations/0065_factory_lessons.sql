-- 0065_factory_lessons.sql
-- What a factory learned from the outcome of its work. A lesson comes from
-- something that happened, waits for a person, and is measured in use. Up-only.

CREATE TABLE IF NOT EXISTS factory_lessons (
    id            TEXT        PRIMARY KEY,
    workspace_id  TEXT        NOT NULL,
    factory_id    TEXT        NOT NULL,
    state         TEXT        NOT NULL DEFAULT 'candidate' CHECK (state IN ('candidate', 'active', 'retired')),
    kind          TEXT        NOT NULL CHECK (kind IN ('rejected', 'corrected', 'reverted', 'stuck')),
    lesson        TEXT        NOT NULL,
    work_item_id  TEXT        NOT NULL DEFAULT '',
    evidence_url  TEXT        NOT NULL DEFAULT '',
    evidence      TEXT        NOT NULL DEFAULT '',        -- what was said or seen, word for word
    files         JSONB       NOT NULL DEFAULT '[]'::jsonb,
    dedupe_key    TEXT        NOT NULL,
    decided_by    TEXT        NOT NULL DEFAULT '',
    decided_at    TIMESTAMPTZ,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (factory_id, dedupe_key)
);
CREATE INDEX IF NOT EXISTS factory_lessons_state_idx ON factory_lessons (factory_id, state, created_at DESC);

-- Which lessons a run got, or would have got: one work item in five works
-- without them, so that there is something to compare with.
CREATE TABLE IF NOT EXISTS factory_lesson_uses (
    lesson_id     TEXT        NOT NULL REFERENCES factory_lessons(id) ON DELETE CASCADE,
    stage_run_id  TEXT        NOT NULL,
    work_item_id  TEXT        NOT NULL,
    held_out      BOOLEAN     NOT NULL,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (lesson_id, stage_run_id)
);

ALTER TABLE factory_publications ADD COLUMN IF NOT EXISTS files JSONB NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE factory_publications ADD COLUMN IF NOT EXISTS closed_reason TEXT NOT NULL DEFAULT '';
-- After the merge: '' while it is watched, then clean, reverted or no_data.
ALTER TABLE factory_publications ADD COLUMN IF NOT EXISTS aftermath TEXT NOT NULL DEFAULT ''
    CHECK (aftermath IN ('', 'clean', 'reverted', 'broke_main', 'no_data'));
ALTER TABLE factory_publications ADD COLUMN IF NOT EXISTS ended_at TIMESTAMPTZ;

-- The daily report is sent once per day, by whichever gateway comes first.
ALTER TABLE factory_autonomy_settings ADD COLUMN IF NOT EXISTS reported_on DATE;
