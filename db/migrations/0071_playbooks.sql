-- 0071_playbooks.sql
-- Text pages with versions in a named space, and playbooks as their first use.
-- A space is found by workspace, kind and owner; for playbooks the owner is a
-- factory, or '' for the workspace itself. Up-only.

CREATE TABLE IF NOT EXISTS page_spaces (
    id            BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    workspace_id  TEXT        NOT NULL CHECK (workspace_id <> ''),
    kind          TEXT        NOT NULL CHECK (kind <> ''),
    owner_id      TEXT        NOT NULL DEFAULT '',
    created_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, kind, owner_id)
);

CREATE TABLE IF NOT EXISTS pages (
    id          BIGINT      GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    space_id    BIGINT      NOT NULL REFERENCES page_spaces(id),
    path        TEXT        NOT NULL,
    revision    INTEGER     NOT NULL CHECK (revision > 0),   -- the current one
    deleted     BOOLEAN     NOT NULL DEFAULT FALSE,
    title       TEXT        NOT NULL DEFAULT '',             -- of the current revision
    first_line  TEXT        NOT NULL DEFAULT '',
    UNIQUE (space_id, path)
);

-- A revision never changes. Only the oldest ones of a page with many go.
-- (R16 keeps factory_definitions, which old runs point to; nothing points here.)
CREATE TABLE IF NOT EXISTS page_revisions (
    page_id      BIGINT      NOT NULL REFERENCES pages(id),
    revision     INTEGER     NOT NULL CHECK (revision > 0),
    content      TEXT        NOT NULL,
    sha256       TEXT        NOT NULL,
    deleted      BOOLEAN     NOT NULL DEFAULT FALSE,         -- the page ends here
    author       TEXT        NOT NULL,
    proposed_by  TEXT        NOT NULL DEFAULT '',            -- who wrote it, if the author only approved it
    comment      TEXT        NOT NULL DEFAULT '',
    created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (page_id, revision)
);

CREATE OR REPLACE FUNCTION page_revisions_immutable() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'page_revisions are immutable';
END $$;
DROP TRIGGER IF EXISTS page_revisions_no_update ON page_revisions;
CREATE TRIGGER page_revisions_no_update BEFORE UPDATE ON page_revisions
    FOR EACH ROW EXECUTE FUNCTION page_revisions_immutable();

-- What an agent would like to change in a playbook. It is not a revision until
-- a person approves it.
CREATE TABLE IF NOT EXISTS playbook_proposals (
    id              TEXT        PRIMARY KEY,
    space_id        BIGINT      NOT NULL REFERENCES page_spaces(id),
    path            TEXT        NOT NULL,
    base_revision   INTEGER     NOT NULL CHECK (base_revision >= 0),  -- 0: a new page
    content         TEXT        NOT NULL,
    why             TEXT        NOT NULL,
    proposed_by     TEXT        NOT NULL,
    run_id          TEXT        NOT NULL DEFAULT '',
    state           TEXT        NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'approved', 'refused')),
    decided_by      TEXT        NOT NULL DEFAULT '',
    decided_at      TIMESTAMPTZ,
    decision_note   TEXT        NOT NULL DEFAULT '',
    revision        INTEGER,                                          -- what it became
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS playbook_proposals_space_idx ON playbook_proposals (space_id, state, created_at DESC);
