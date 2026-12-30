-- 0081_knowledge_documents_ws_id_idx.sql
-- Supports keyset pagination ordered by id DESC scoped to workspace_id
-- (cmd/gatewayd/wire_knowledge_mcp.go ListFiles) without scanning
-- knowledge_documents_pkey across other tenants.
-- Follow-up to independent live-verifier audit of PR #143 (Q10).
-- Up-only and idempotent (R7).

CREATE INDEX IF NOT EXISTS knowledge_documents_ws_id_idx
    ON knowledge_documents (workspace_id, id DESC);
