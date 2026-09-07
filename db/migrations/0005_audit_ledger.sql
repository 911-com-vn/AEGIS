-- AEGIS audit ledger (spec §20.4). Append-only with hash chain.

CREATE TABLE IF NOT EXISTS audit_ledger (
    ledger_seq       BIGSERIAL PRIMARY KEY,
    occurred_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    tenant_id        TEXT NOT NULL,
    dept_id          TEXT,
    workspace_id     TEXT NOT NULL,
    task_id          TEXT,
    run_id           TEXT,
    principal_id     TEXT NOT NULL,
    authority_chain  JSONB NOT NULL,
    action           TEXT NOT NULL,
    feature_flag     TEXT,
    command          TEXT,
    outcome          TEXT NOT NULL CHECK (outcome IN ('ok','denied','failed','safe_abort')),
    approval_id      TEXT,
    prev_hash        BYTEA NOT NULL,
    row_hash         BYTEA NOT NULL
);

-- Index for the most common query: "audit events for a run"
CREATE INDEX IF NOT EXISTS audit_ledger_run_id_idx ON audit_ledger (run_id);
CREATE INDEX IF NOT EXISTS audit_ledger_tenant_idx ON audit_ledger (tenant_id, occurred_at);

-- Enforce append-only (spec §20.4: S6 enforced).
-- The migration that creates this table must also REVOKE UPDATE, DELETE
-- from the application role. The trigger below is belt-and-suspenders.
CREATE OR REPLACE FUNCTION audit_ledger_block_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'audit_ledger is append-only; UPDATE/DELETE forbidden';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER audit_ledger_no_update
BEFORE UPDATE ON audit_ledger
FOR EACH ROW EXECUTE FUNCTION audit_ledger_block_mutation();

CREATE TRIGGER audit_ledger_no_delete
BEFORE DELETE ON audit_ledger
FOR EACH ROW EXECUTE FUNCTION audit_ledger_block_mutation();
