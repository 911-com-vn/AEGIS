-- 0070_decision_log.sql
-- What was decided, by whom and why. Rows never change: an outcome or a
-- reversal is a new row whose about names the first one. Up-only.

CREATE TABLE IF NOT EXISTS decision_log (
    id            BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id  TEXT        NOT NULL CHECK (workspace_id <> ''),
    factory_id    TEXT        NOT NULL DEFAULT '',
    work_item_id  TEXT        NOT NULL DEFAULT '',
    about         BIGINT      CHECK (about < id),
    decision      TEXT        NOT NULL CHECK (char_length(decision) BETWEEN 1 AND 1000),
    reasoning     TEXT        NOT NULL DEFAULT '' CHECK (char_length(reasoning) <= 4000),
    context       TEXT        NOT NULL DEFAULT '' CHECK (char_length(context) <= 4000),
    outcome       TEXT        NOT NULL DEFAULT '' CHECK (char_length(outcome) <= 4000),
    made_by_kind  TEXT        NOT NULL CHECK (made_by_kind IN ('human', 'agent', 'system')),
    made_by       TEXT        NOT NULL CHECK (char_length(made_by) BETWEEN 1 AND 200),
    link          TEXT        NOT NULL DEFAULT '' CHECK (char_length(link) <= 1000),
    dedupe_key    TEXT,                                  -- NULL when a person wrote it
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, id),
    UNIQUE (workspace_id, dedupe_key),
    -- The first entry is one of the same workspace.
    FOREIGN KEY (workspace_id, about) REFERENCES decision_log (workspace_id, id)
);
CREATE INDEX IF NOT EXISTS decision_log_factory_idx ON decision_log (workspace_id, factory_id, id DESC);
CREATE INDEX IF NOT EXISTS decision_log_about_idx ON decision_log (workspace_id, about) WHERE about IS NOT NULL;

-- Same guard as audit_ledger (0005, 0034).
CREATE OR REPLACE FUNCTION decision_log_block_mutation()
RETURNS TRIGGER AS $$
BEGIN
    RAISE EXCEPTION 'decision_log is append-only; add a new entry about the first one';
END;
$$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS decision_log_no_change ON decision_log;
CREATE TRIGGER decision_log_no_change
BEFORE UPDATE OR DELETE ON decision_log
FOR EACH ROW EXECUTE FUNCTION decision_log_block_mutation();

DROP TRIGGER IF EXISTS decision_log_no_truncate ON decision_log;
CREATE TRIGGER decision_log_no_truncate
BEFORE TRUNCATE ON decision_log
FOR EACH STATEMENT EXECUTE FUNCTION decision_log_block_mutation();

REVOKE UPDATE, DELETE, TRUNCATE ON decision_log FROM PUBLIC;
