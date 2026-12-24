-- 0027_arch_ui_301_500.sql
-- F17-Δ26 (#366, #374, #381): Up-only migration adding auth event journal,
-- messaging idempotency keys, and operator presence sessions.
-- Follows R7 (0005–0026 untouched).

CREATE TABLE IF NOT EXISTS auth_event_journal (
    id           BIGSERIAL PRIMARY KEY,
    event_type   TEXT NOT NULL,
    principal_id TEXT NOT NULL,
    outcome      TEXT NOT NULL,
    reason       TEXT,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS messaging_idempotency_keys (
    idem_key    TEXT PRIMARY KEY,
    expires_at  TIMESTAMPTZ NOT NULL,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS operator_presence_sessions (
    principal_id TEXT PRIMARY KEY,
    state        TEXT NOT NULL CHECK (state IN ('online', 'away', 'offline')),
    last_seen_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
