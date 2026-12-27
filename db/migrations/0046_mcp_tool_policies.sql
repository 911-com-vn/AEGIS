-- Migration 0046: MCP Risk-Classified Tool Policies & Revocable Trust Rules (Paperclip Wave 3)
-- Up-only (R7). Separates tool visibility (mcp_agent_grants) from call-time policy
-- evaluation (allow / require_approval / block) and revocable trust rules.

CREATE TABLE IF NOT EXISTS mcp_tool_policies (
  id                 TEXT PRIMARY KEY,
  workspace_id       TEXT NOT NULL,
  server_name        TEXT NOT NULL,
  tool_name          TEXT NOT NULL,
  risk_level         TEXT NOT NULL DEFAULT 'read',
  policy_action      TEXT NOT NULL DEFAULT 'allow',
  rate_limit_per_min INT  NOT NULL DEFAULT 0,
  status             TEXT NOT NULL DEFAULT 'active',
  updated_by         TEXT NOT NULL DEFAULT '',
  updated_at         TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (workspace_id, server_name, tool_name)
);

CREATE INDEX IF NOT EXISTS idx_mcp_tool_policies_ws_srv
  ON mcp_tool_policies (workspace_id, server_name);

CREATE TABLE IF NOT EXISTS mcp_trust_rules (
  id           TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL,
  principal_id TEXT NOT NULL,
  server_name  TEXT NOT NULL,
  tool_name    TEXT NOT NULL,
  granted_by   TEXT NOT NULL,
  expires_at   TIMESTAMPTZ,
  revoked_at   TIMESTAMPTZ,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_mcp_trust_rules_lookup
  ON mcp_trust_rules (workspace_id, principal_id, server_name, tool_name)
  WHERE revoked_at IS NULL;
