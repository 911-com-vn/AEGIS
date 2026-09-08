-- F4 capabilities (spec §F4.3). Append-only (S6 per F3 pattern).

CREATE TABLE IF NOT EXISTS capabilities (
    id                BIGSERIAL PRIMARY KEY,
    token_id          TEXT NOT NULL UNIQUE,
    issuer_id         TEXT NOT NULL,
    issuer_kind       TEXT NOT NULL CHECK (issuer_kind IN ('human','agent')),
    workspace_id      TEXT NOT NULL,
    subject_id        TEXT NOT NULL,
    subject_kind      TEXT NOT NULL CHECK (subject_kind IN ('human','agent')),
    scope             JSONB NOT NULL,
    risk_class        TEXT NOT NULL CHECK (risk_class IN ('read','write.local','write.shared','destructive')),
    depth             INT NOT NULL,
    max_depth         INT NOT NULL,
    parent_token_id   TEXT,
    authority_chain   JSONB NOT NULL,
    expires_at        TIMESTAMPTZ NOT NULL,
    revoked           BOOLEAN NOT NULL DEFAULT FALSE,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE INDEX IF NOT EXISTS capabilities_workspace_idx ON capabilities (workspace_id);
CREATE INDEX IF NOT EXISTS capabilities_subject_idx  ON capabilities (subject_id);

-- F3-style S6: append-only via BEFORE UPDATE OR DELETE trigger.
CREATE OR REPLACE FUNCTION capabilities_block_mutation() RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'capabilities is append-only; UPDATE/DELETE forbidden (S6)';
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER capabilities_no_update BEFORE UPDATE ON capabilities
    FOR EACH ROW EXECUTE FUNCTION capabilities_block_mutation();
CREATE TRIGGER capabilities_no_delete BEFORE DELETE ON capabilities
    FOR EACH ROW EXECUTE FUNCTION capabilities_block_mutation();