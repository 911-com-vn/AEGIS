-- 0040_node_cert_revocations.sql
-- Admin-initiated node certificate revocations (by serial number), supplementing
-- AEGIS_TLS_CLIENT_CRL_FILE so revocations survive restarts and apply across all
-- gateway replicas without storing the CA private key on the gateway host.

CREATE TABLE IF NOT EXISTS node_cert_revocations (
  serial_dec TEXT PRIMARY KEY,
  serial_hex TEXT NOT NULL,
  node_id    TEXT,
  reason     TEXT,
  revoked_by TEXT NOT NULL,
  revoked_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS node_cert_revocations_node_idx
  ON node_cert_revocations (node_id)
  WHERE node_id IS NOT NULL;
