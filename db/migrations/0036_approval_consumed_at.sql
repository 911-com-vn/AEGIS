-- 0036_approval_consumed_at.sql
-- An approved MCP tool call (action mcp.tool) may run once. consumed_at is set
-- in the same statement that checks it is still NULL, so two concurrent calls
-- cannot both use one approval.

ALTER TABLE approvals ADD COLUMN IF NOT EXISTS consumed_at TIMESTAMPTZ;
