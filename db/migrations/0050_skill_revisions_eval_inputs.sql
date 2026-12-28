-- Migration 0050: Skill Version History, Saved Eval Inputs & Worker Instruction Revisions (Paperclip Wave 8)
-- Up-only (R7).

CREATE TABLE IF NOT EXISTS skill_revisions (
  id          TEXT PRIMARY KEY,
  workspace_id TEXT NOT NULL,
  skill_name  TEXT NOT NULL,
  version     INT  NOT NULL,
  content     TEXT NOT NULL,
  checksum    TEXT NOT NULL,
  change_note TEXT NOT NULL DEFAULT '',
  created_by  TEXT NOT NULL,
  created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (workspace_id, skill_name, version)
);

CREATE TABLE IF NOT EXISTS skill_eval_inputs (
  id                  TEXT PRIMARY KEY,
  workspace_id        TEXT NOT NULL,
  skill_name          TEXT NOT NULL,
  title               TEXT NOT NULL,
  input_prompt        TEXT NOT NULL,
  expected_assertions JSONB NOT NULL DEFAULT '[]'::jsonb,
  last_run_status     TEXT,
  last_run_output     TEXT,
  last_run_at         TIMESTAMPTZ,
  created_by          TEXT NOT NULL,
  created_at          TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS worker_instruction_revisions (
  id             TEXT PRIMARY KEY,
  factory_id     TEXT NOT NULL,
  worker_name    TEXT NOT NULL,
  snapshot_id    TEXT NOT NULL,
  content_sha256 TEXT NOT NULL,
  diff_summary   TEXT NOT NULL DEFAULT '',
  created_by     TEXT NOT NULL,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_worker_instruction_revisions_lookup
  ON worker_instruction_revisions (factory_id, worker_name, created_at DESC);
