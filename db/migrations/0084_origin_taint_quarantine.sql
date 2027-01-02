-- 0084_origin_taint_quarantine.sql — [911-679][M3.1]
-- Persistent monotonic origin_taint propagation and low_trust_review quarantine
-- across run_state, work_items, factory_proposals, and automations.

ALTER TABLE run_state
    ADD COLUMN IF NOT EXISTS origin_taint JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS trust_tier   TEXT  NOT NULL DEFAULT 'standard'
        CHECK (trust_tier IN ('standard', 'low_trust', 'low_trust_review'));

ALTER TABLE work_items
    ADD COLUMN IF NOT EXISTS origin_taint JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS trust_tier   TEXT  NOT NULL DEFAULT 'standard'
        CHECK (trust_tier IN ('standard', 'low_trust', 'low_trust_review'));

ALTER TABLE factory_proposals
    ADD COLUMN IF NOT EXISTS origin_taint JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS trust_tier   TEXT  NOT NULL DEFAULT 'standard'
        CHECK (trust_tier IN ('standard', 'low_trust', 'low_trust_review'));

ALTER TABLE automations
    ADD COLUMN IF NOT EXISTS origin_taint JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS trust_tier   TEXT  NOT NULL DEFAULT 'standard'
        CHECK (trust_tier IN ('standard', 'low_trust', 'low_trust_review'));
