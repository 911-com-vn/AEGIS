-- 0072_learning_stores.sql
-- Memory of one person, approval of what is shared, lessons from work that
-- succeeded after trouble, and what the curator needs. Up-only.

-- scope 'user': scope_id is the principal, and nobody else may read the row.
ALTER TABLE memory_entries DROP CONSTRAINT IF EXISTS memory_entries_scope_kind_check;
ALTER TABLE memory_entries ADD CONSTRAINT memory_entries_scope_kind_check
    CHECK (scope_kind IN ('workspace', 'factory', 'agent', 'user'));
ALTER TABLE memory_entries DROP CONSTRAINT IF EXISTS memory_entries_kind_check;
ALTER TABLE memory_entries ADD CONSTRAINT memory_entries_kind_check
    CHECK (kind IN ('fact', 'rule', 'lesson', 'playbook', 'decision') OR (kind = 'profile' AND scope_kind = 'user'));

-- A workspace or factory entry reaches an agent only once an admin approved it.
ALTER TABLE memory_entries ADD COLUMN IF NOT EXISTS approved_by TEXT NOT NULL DEFAULT '';
-- Why the curator thinks a person should retire this, or ''.
ALTER TABLE memory_entries ADD COLUMN IF NOT EXISTS retire_proposed TEXT NOT NULL DEFAULT '';
-- The entry with the same text that took this one over, or ''.
ALTER TABLE memory_entries ADD COLUMN IF NOT EXISTS merged_into TEXT NOT NULL DEFAULT '';

ALTER TABLE factory_lessons DROP CONSTRAINT IF EXISTS factory_lessons_kind_check;
ALTER TABLE factory_lessons ADD CONSTRAINT factory_lessons_kind_check
    CHECK (kind IN ('rejected', 'corrected', 'reverted', 'stuck', 'solved'));
ALTER TABLE factory_lessons ADD COLUMN IF NOT EXISTS retire_proposed TEXT NOT NULL DEFAULT '';
ALTER TABLE factory_lessons ADD COLUMN IF NOT EXISTS merged_into TEXT NOT NULL DEFAULT '';

-- A person added commits of their own before the merge.
ALTER TABLE factory_publications ADD COLUMN IF NOT EXISTS changed_by_person BOOLEAN NOT NULL DEFAULT FALSE;
