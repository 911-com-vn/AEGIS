-- 0028_audit_ledger_no_truncate.sql
-- The row-level UPDATE/DELETE triggers from 0005 do not fire on TRUNCATE, so
-- the whole ledger could be wiped in one statement. Same fix as
-- factory_definitions in 0016.
--
-- A table owner can still disable triggers: production must run the gateway
-- as a non-owner role without UPDATE, DELETE or TRUNCATE on audit_ledger.

DROP TRIGGER IF EXISTS audit_ledger_no_truncate ON audit_ledger;
CREATE TRIGGER audit_ledger_no_truncate
BEFORE TRUNCATE ON audit_ledger
FOR EACH STATEMENT EXECUTE FUNCTION audit_ledger_block_mutation();

REVOKE UPDATE, DELETE, TRUNCATE ON audit_ledger FROM PUBLIC;
