-- 0035_run_started_by.sql
-- Who started a run, and, on the ledger row of an approval decision, who had
-- started the run the approval belongs to. A person may approve what their own
-- run asks for; these columns make such decisions visible:
--
--   SELECT * FROM audit_ledger
--    WHERE action LIKE 'approval.%' AND principal_id = run_started_by;
--
-- NULL means unknown: rows from before this migration, and decisions on
-- approvals that belong to no run. Existing ledger hashes stay valid, because
-- an empty value is left out of the hashed JSON.

ALTER TABLE run_state    ADD COLUMN IF NOT EXISTS started_by     TEXT;
ALTER TABLE audit_ledger ADD COLUMN IF NOT EXISTS run_started_by TEXT;
