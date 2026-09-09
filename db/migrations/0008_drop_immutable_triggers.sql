-- db/migrations/0008_drop_immutable_triggers.sql
--
-- P1-C4 fix (F0-F11 review): the approvals + capabilities tables had
-- BEFORE UPDATE / BEFORE DELETE triggers that made decision persistence
-- and capability revocation physically impossible. The triggers were
-- copied from the F3 audit_ledger pattern but the immutable invariant
-- is correct ONLY for the audit ledger (which is the chain of trust
-- itself). Mutable state tables (approvals, capabilities) MUST be
-- updatable.
--
-- This migration:
--   1. Drops the BEFORE UPDATE / BEFORE DELETE triggers on approvals
--   2. Drops the BEFORE UPDATE / BEFORE DELETE triggers on capabilities
--   3. Keeps the audit_ledger triggers (F3 S6) intact
--   4. Adds an updated_at column on both tables for the P0-C3
--      decision endpoint to track when a state transition happened
--      (separate from created_at which records the initial request).
--
-- After this migration runs, the Go code (internal/router/approval.go)
-- can persist decisions via ApprovalStore.Update; the F5 escalation
-- worker can flip state to expired/denied; capability revocation can
-- set revoked=true.

ALTER TABLE approvals
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

ALTER TABLE capabilities
    ADD COLUMN IF NOT EXISTS updated_at TIMESTAMPTZ NOT NULL DEFAULT now();

DROP TRIGGER IF EXISTS approvals_no_update ON approvals;
DROP TRIGGER IF EXISTS approvals_no_delete ON approvals;
DROP FUNCTION IF EXISTS approvals_block_mutation();

DROP TRIGGER IF EXISTS capabilities_no_update ON capabilities;
DROP TRIGGER IF EXISTS capabilities_no_delete ON capabilities;
DROP FUNCTION IF EXISTS capabilities_block_mutation();

-- Note: audit_ledger's BEFORE UPDATE / BEFORE DELETE triggers
-- (db/migrations/0005_audit_ledger.sql) are intentionally NOT touched
-- here. The audit ledger remains append-only.
