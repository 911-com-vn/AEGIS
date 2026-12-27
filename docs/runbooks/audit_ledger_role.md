# Non-Owner Database Role for `audit_ledger` (0034 Hardening)

Migration `0034_audit_ledger_no_truncate.sql` adds a `BEFORE TRUNCATE` trigger on `audit_ledger`, which stops accidental truncation by normal sessions, **but a table owner or superuser can always disable triggers**.

## Setup Steps

1. Run [audit_ledger_role.sql](./audit_ledger_role.sql) as your PostgreSQL admin/owner (replace `<PASSWORD>`).
2. Confirm `aegis_audit_writer` **cannot** run `UPDATE`, `DELETE`, or `TRUNCATE` on `audit_ledger`:
   ```sql
   SET ROLE aegis_audit_writer;
   TRUNCATE audit_ledger; -- MUST fail with permission denied
   RESET ROLE;
   ```
3. Configure the runtime gateway DSN to use a non-owner role (keep the owner role strictly for running migrations during deploy).
