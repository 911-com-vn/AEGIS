-- docs/runbooks/audit_ledger_role.sql
-- Hardening template for migration 0034 (audit_ledger append-only ledger).
-- Run as a PostgreSQL superuser / DB owner; replace <PASSWORD> before running.

DO $$
BEGIN
  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'aegis_audit_writer') THEN
    CREATE ROLE aegis_audit_writer LOGIN PASSWORD '<PASSWORD>' NOSUPERUSER NOCREATEDB NOCREATEROLE;
  END IF;
END $$;

REVOKE ALL ON TABLE audit_ledger FROM PUBLIC;
REVOKE UPDATE, DELETE, TRUNCATE ON TABLE audit_ledger FROM aegis_audit_writer;
GRANT SELECT, INSERT ON TABLE audit_ledger TO aegis_audit_writer;
GRANT USAGE, SELECT ON SEQUENCE audit_ledger_ledger_seq_seq TO aegis_audit_writer;
