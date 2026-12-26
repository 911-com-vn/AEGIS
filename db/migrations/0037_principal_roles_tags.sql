-- 0037_principal_roles_tags.sql
-- F12 D3: persist roles & tags on principals (matching JSONB style of 0031_principals_registry.sql).
ALTER TABLE principals
    ADD COLUMN IF NOT EXISTS roles JSONB NOT NULL DEFAULT '[]'::jsonb,
    ADD COLUMN IF NOT EXISTS tags  JSONB NOT NULL DEFAULT '[]'::jsonb;
