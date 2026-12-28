-- Migration 0052: Chat Connectors (Telegram/Discord/Email) & Node Pre-Flight Probes (Paperclip Wave 10)
-- Up-only (R7).

CREATE TABLE IF NOT EXISTS chat_connector_bindings (
  id                   TEXT PRIMARY KEY,
  workspace_id         TEXT NOT NULL,
  provider             TEXT NOT NULL, -- telegram | discord | email
  external_channel_id  TEXT NOT NULL,
  factory_id           TEXT,
  enabled              BOOLEAN NOT NULL DEFAULT TRUE,
  allow_gate_decisions BOOLEAN NOT NULL DEFAULT FALSE,
  secret_ref           TEXT NOT NULL DEFAULT '',
  created_by           TEXT NOT NULL,
  created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (provider, external_channel_id)
);

CREATE TABLE IF NOT EXISTS node_probe_results (
  node_id       TEXT NOT NULL,
  engine        TEXT NOT NULL,
  status        TEXT NOT NULL, -- ok | verifying | unavailable
  failure_class TEXT NOT NULL DEFAULT '',
  retryable     BOOLEAN NOT NULL DEFAULT FALSE,
  detail        TEXT NOT NULL DEFAULT '',
  probed_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (node_id, engine)
);
