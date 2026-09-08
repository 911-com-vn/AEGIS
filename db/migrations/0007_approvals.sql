-- F4 approvals (spec §F4.3). Append-only (S6 per F3 pattern).

CREATE TABLE IF NOT EXISTS approvals (
    id                BIGSERIAL PRIMARY KEY,
    approval_id       TEXT NOT NULL UNIQUE,
    task_id           TEXT,
    run_id            TEXT,
    principal_id      TEXT NOT NULL,
    workspace_id      TEXT NOT NULL,
    action            TEXT NOT NULL,
    risk_class        TEXT NOT NULL CHECK (risk_class IN ('write.local','write.shared','destructive')),
    payload           JSONB NOT NULL,
    state             TEXT NOT NULL CHECK (state IN ('pending','approved','denied','expired')),
    decision_by       TEXT,
    decision_at       TIMESTAMPTZ,
    decision_reason   TEXT,
    expires_at        TIMESTAMPTZ NOT NULL,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS approvals_state_idx ON approvals (state, created_at);
CREATE INDEX IF NOT EXISTS approvals_run_idx ON approvals (run_id);

-- S6 append-only (same F3 pattern).
CREATE OR REPLACE FUNCTION approvals_block_mutation() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'approvals is append-only; UPDATE/DELETE forbidden (S6)';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER approvals_no_update BEFORE UPDATE ON approvals
    FOR EACH ROW EXECUTE FUNCTION approvals_block_mutation();
CREATE TRIGGER approvals_no_delete BEFORE DELETE ON approvals
    FOR EACH ROW EXECUTE FUNCTION approvals_block_mutation();