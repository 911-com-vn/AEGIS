-- 0079_two_gateways.sql
-- What several gateways on one database must agree on. Up-only, idempotent.

-- Things that may happen once: a request with an idempotency key, the charge of
-- a run. Expired rows count as absent and are removed by the retention job.
CREATE TABLE IF NOT EXISTS shared_claims (
    key         TEXT        PRIMARY KEY,
    value       TEXT        NOT NULL DEFAULT '',
    expires_at  TIMESTAMPTZ NOT NULL
);
CREATE INDEX IF NOT EXISTS shared_claims_expires_idx ON shared_claims (expires_at);

-- Every node as the gateway that holds its tunnel sees it.
CREATE TABLE IF NOT EXISTS node_presence (
    node_id            TEXT        PRIMARY KEY,
    gateway_id         TEXT        NOT NULL,          -- holds the tunnel, or held it last
    online             BOOLEAN     NOT NULL,
    heard_at           TIMESTAMPTZ NOT NULL,
    active             BOOLEAN     NOT NULL DEFAULT TRUE,  -- FALSE: on standby
    labels             TEXT[]      NOT NULL DEFAULT '{}',
    models             JSONB       NOT NULL DEFAULT '[]',
    default_model      TEXT        NOT NULL DEFAULT '',
    confirms_dispatch  BOOLEAN     NOT NULL DEFAULT FALSE
);

-- The node that a run was sent to. Set before it is sent, so that a gateway that
-- takes over the dispatch asks the same node.
ALTER TABLE run_state ADD COLUMN IF NOT EXISTS offered_node TEXT;
CREATE INDEX IF NOT EXISTS run_state_offered_idx ON run_state (offered_node)
    WHERE offered_node IS NOT NULL AND status IN ('QUEUED', 'RUNNING');
