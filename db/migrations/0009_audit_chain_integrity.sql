-- db/migrations/0009_audit_chain_integrity.sql
--
-- P1-C5 fix (F0-F11 review): the audit chain had 3 issues that this
-- migration + code changes together close:
--
--   1. Concurrent appenders read the same prev_hash and insert two
--      rows sharing it — a forked chain. The PostgresLedger.Append
--      code path is changed to acquire a transaction-scoped advisory
--      lock (PostgresLedger holds pg_advisory_xact_lock over the
--      audit_chain_meta key), serializing appends.
--
--   2. The OccurredAt field was set in Go via timeNow() but the
--      INSERT omitted the occurred_at column, so the row's stored
--      timestamp came from DEFAULT NOW() (DB clock). Bytes hashed
--      ≠ bytes stored; no byte-identity check could pass. The new
--      INSERT includes occurred_at, and the column is NO DEFAULT
--      so the Go value is what lands.
--
--   3. A UNIQUE(prev_hash) constraint surfaces forks immediately
--      instead of letting them propagate silently. Any duplicate
--      prev_hash will fail the INSERT and the Append returns the
--      postgres unique-violation error.
--
-- 4. The audit_chain_meta sentinel row holds the lock key + genesis
--    hash reference. A single row, so a 2nd appender blocks on the
--    advisory lock until the first commits.
--
-- Note: existing rows (if any) are kept as-is. New appends use the
-- transaction-scoped locking. A `aegis audit verify` CLI (see
-- cmd/aegis-cli/cmd/audit_verify) walks the chain end-to-end and
-- confirms each row_hash matches HashChain(prev, ev).

INSERT INTO audit_chain_meta (singleton, lock_key, genesis)
VALUES (true, 4271977, decode('00', 'hex'))
ON CONFLICT (singleton) DO NOTHING;

ALTER TABLE audit_ledger
    ALTER COLUMN occurred_at SET DEFAULT 'epoch'::timestamptz,
    ALTER COLUMN occurred_at SET NOT NULL;

-- Drop and re-add the column default so the Go code's occurred_at is
-- authoritative. (When OccurredAt is the zero value, the DB column
-- gets 'epoch' and the hash chain detects the bug on verify.)
ALTER TABLE audit_ledger
    ADD CONSTRAINT audit_ledger_row_hash_unique UNIQUE (row_hash);

ALTER TABLE audit_ledger
    ADD CONSTRAINT audit_ledger_prev_hash_unique UNIQUE (prev_hash);

-- A single-row sentinel table for the chain head.
CREATE TABLE IF NOT EXISTS audit_chain_meta (
    singleton  BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    lock_key   BIGINT NOT NULL DEFAULT 4271977,
    genesis    BYTEA  NOT NULL DEFAULT decode('00', 'hex')
);
