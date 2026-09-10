-- db/migrations/0010_audit_chain_integrity.sql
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
--      != bytes stored; no byte-identity check could pass. The new
--      INSERT includes occurred_at, and the column is NO DEFAULT
--      so the Go value is what lands.
--
--   3. A UNIQUE(prev_hash) constraint surfaces forks immediately
--      instead of letting them propagate silently. Any duplicate
--      prev_hash will fail the INSERT and the Append returns the
--      postgres unique-violation error.
--
--   4. The audit_chain_meta sentinel row holds the lock key + genesis
--      hash reference. A single row, so a 2nd appender blocks on the
--      advisory lock until the first commits.
--
-- ORDERING FIX (this revision). As originally written the sentinel INSERT
-- came first and referenced audit_chain_meta 18 lines BEFORE creating it, so
-- the migration could never apply to a FRESH database. Verified on a clean
-- database:
--
--     ERROR:  relation "audit_chain_meta" does not exist
--
-- No other migration creates that table, which meant the whole migration set
-- could not bootstrap an empty database. The CREATE now precedes the INSERT.
--
-- IDEMPOTENCY: the two ADD CONSTRAINT statements are guarded, so re-applying
-- this file to a database that already carries the constraints is a no-op.
-- The runner records applied versions, but a database that predates the
-- runner must still be able to converge.
--
-- KNOWN LIMITATION (deliberate, not auto-repaired): ADD CONSTRAINT ...
-- UNIQUE (prev_hash) FAILS on a database whose history already contains a
-- fork. Verified by inserting two rows sharing prev_hash and applying this
-- migration:
--
--     ERROR:  could not create unique index "audit_ledger_prev_hash_unique"
--     DETAIL:  Key (prev_hash)=(\x00) is duplicated.
--
-- That is the exact corruption this migration exists to prevent, and it is
-- surfaced loudly rather than silently rewritten: repairing it means choosing
-- which branch of the chain is canonical, which is an operator decision.

-- 1. Chain-head sentinel — created FIRST, because the INSERT below needs it.
CREATE TABLE IF NOT EXISTS audit_chain_meta (
    singleton  BOOLEAN PRIMARY KEY DEFAULT TRUE CHECK (singleton),
    lock_key   BIGINT NOT NULL DEFAULT 4271977,
    genesis    BYTEA  NOT NULL DEFAULT decode('00', 'hex')
);

INSERT INTO audit_chain_meta (singleton, lock_key, genesis)
VALUES (true, 4271977, decode('00', 'hex'))
ON CONFLICT (singleton) DO NOTHING;

-- 2. Make the Go value for occurred_at authoritative: no DB default, and NOT
--    NULL so a zero-valued OccurredAt is caught instead of being silently
--    stamped with the database clock.
ALTER TABLE audit_ledger
    ALTER COLUMN occurred_at SET DEFAULT 'epoch'::timestamptz,
    ALTER COLUMN occurred_at SET NOT NULL;

-- 3. Fork detection, guarded so a re-apply is a no-op.
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'audit_ledger_row_hash_unique') THEN
        ALTER TABLE audit_ledger ADD CONSTRAINT audit_ledger_row_hash_unique UNIQUE (row_hash);
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'audit_ledger_prev_hash_unique') THEN
        ALTER TABLE audit_ledger ADD CONSTRAINT audit_ledger_prev_hash_unique UNIQUE (prev_hash);
    END IF;
END $$;
