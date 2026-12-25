-- 0029_approval_binding_fields.sql
-- Adds cryptographic approval binding fields (A2 / A10 / §9.3) and allows
-- risk_class='egress' (up-only, idempotent; never edits shipped 0005-0028).

ALTER TABLE approvals
    ADD COLUMN IF NOT EXISTS command_hash TEXT,
    ADD COLUMN IF NOT EXISTS nonce TEXT,
    ADD COLUMN IF NOT EXISTS authority_chain JSONB NOT NULL DEFAULT '[]'::jsonb;

-- Backfill empty authority_chain from principal_id for existing rows so N5/A10
-- reads always return at least the originating requester.
UPDATE approvals
   SET authority_chain = jsonb_build_array(principal_id)
 WHERE (authority_chain IS NULL OR jsonb_array_length(authority_chain) = 0)
   AND principal_id <> '';

-- Widen risk_class CHECK constraint to include 'egress'. Drop dynamically in
-- case the constraint was created with a non-default name.
DO $$
DECLARE
    cname TEXT;
BEGIN
    SELECT c.conname INTO cname
      FROM pg_constraint c
      JOIN pg_class t ON t.oid = c.conrelid
     WHERE t.relname = 'approvals'
       AND c.contype = 'c'
       AND pg_get_constraintdef(c.oid) ILIKE '%risk_class%';
    IF cname IS NOT NULL THEN
        EXECUTE format('ALTER TABLE approvals DROP CONSTRAINT %I', cname);
    END IF;
    ALTER TABLE approvals
        ADD CONSTRAINT approvals_risk_class_check
        CHECK (risk_class IN ('write.local', 'write.shared', 'egress', 'destructive'));
END
$$;
