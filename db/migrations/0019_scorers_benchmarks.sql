-- F18 Scorers + Benchmarks — spec 2026-12-21-aegis-f18-scorers-benchmarks-design.md §3.
-- Up-only, 1 transaction (R7); never edit shipped migrations.
-- No cross-FK to F15-F17 tables (only IDs); internal F18 FKs use ON DELETE CASCADE where specified.

BEGIN;

CREATE TABLE IF NOT EXISTS scorer_results (
  id                      TEXT PRIMARY KEY CHECK (id ~ '^scor_[0-9A-HJKMNP-TV-Z]{26}$'), -- scor_<ULID>
  workspace_id            TEXT NOT NULL,
  factory_id              TEXT NOT NULL,
  definition_snapshot_id  TEXT NOT NULL,                      -- fdef_...
  scorer_slug             TEXT NOT NULL,
  scorer_name             TEXT,
  scorer_sha256           TEXT NOT NULL CHECK (scorer_sha256 ~ '^[0-9a-f]{64}$'), -- sha256(frontmatter + rubric)
  target_kind             TEXT NOT NULL CHECK (target_kind IN ('worker','stage','task')),
  worker_slug             TEXT,                               -- worker bị chấm (F20 gom failures)
  stage                   TEXT,
  stage_run_id            TEXT,
  work_item_id            TEXT,
  run_id                  TEXT,
  trial_id                TEXT,
  subject_kind            TEXT NOT NULL CHECK (subject_kind IN ('run','work_item','trial')),
  subject_id              TEXT NOT NULL,
  status                  TEXT NOT NULL DEFAULT 'queued'
                          CHECK (status IN ('queued','running','succeeded','unknown')),
  classification          TEXT,                               -- label value
  score                   NUMERIC(4,3) CHECK (score >= 0 AND score <= 1),
  passed                  BOOLEAN,
  reasoning               TEXT,
  judge_provider          TEXT, judge_model TEXT, judge_route TEXT,
  input_tokens            INT, output_tokens INT,
  cost_tenths             BIGINT CHECK (cost_tenths >= 0),
  budget_task_id          TEXT NOT NULL CHECK (budget_task_id LIKE 'scor:%'), -- B5: 'scor:...'
  budget_error            TEXT,
  sampled                 BOOLEAN NOT NULL DEFAULT TRUE,
  trigger                 TEXT NOT NULL DEFAULT 'auto' CHECK (trigger IN ('auto','manual','benchmark')),
  attempt                 INT NOT NULL DEFAULT 0 CHECK (attempt >= 0 AND attempt <= 3),
  error_code              TEXT, error_message TEXT,
  dedupe_key              TEXT NOT NULL,
  is_current              BOOLEAN NOT NULL DEFAULT TRUE,
  supersedes_id           TEXT REFERENCES scorer_results(id),
  lease_expires_at        TIMESTAMPTZ,
  created_at              TIMESTAMPTZ NOT NULL DEFAULT now(),
  completed_at            TIMESTAMPTZ,
  CONSTRAINT scorer_results_result_shape CHECK (
    (status = 'succeeded' AND classification IS NOT NULL AND score IS NOT NULL AND passed IS NOT NULL)
    OR (status <> 'succeeded' AND classification IS NULL AND score IS NULL AND passed IS NULL))
);
CREATE UNIQUE INDEX IF NOT EXISTS scorer_results_dedupe_uq ON scorer_results (dedupe_key);
CREATE UNIQUE INDEX IF NOT EXISTS scorer_results_current_uq
  ON scorer_results (factory_id, scorer_slug, subject_kind, subject_id) WHERE is_current;
CREATE INDEX IF NOT EXISTS scorer_results_run_idx ON scorer_results (run_id, scorer_slug, created_at DESC);
CREATE INDEX IF NOT EXISTS scorer_results_worker_idx ON scorer_results (factory_id, worker_slug, passed, created_at DESC);
CREATE INDEX IF NOT EXISTS scorer_results_workitem_idx ON scorer_results (work_item_id, created_at DESC);

CREATE TABLE IF NOT EXISTS benchmark_suites (             -- snapshot bất biến theo definition snapshot
  id TEXT PRIMARY KEY CHECK (id ~ '^bench_[0-9A-HJKMNP-TV-Z]{26}$'), -- bench_<ULID>
  workspace_id TEXT NOT NULL, factory_id TEXT NOT NULL,
  definition_snapshot_id TEXT NOT NULL,
  suite_slug TEXT NOT NULL, name TEXT NOT NULL, description TEXT,
  target_kind TEXT NOT NULL CHECK (target_kind IN ('worker','stage','task')),
  target_ref TEXT,                                        -- worker/stage name; NULL nếu task
  suite_sha256 TEXT NOT NULL CHECK (suite_sha256 ~ '^[0-9a-f]{64}$'),
  manifest JSONB NOT NULL,                                -- configurations, correctnessScorer, task slugs
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (definition_snapshot_id, suite_slug)
);

CREATE TABLE IF NOT EXISTS benchmark_tasks (
  id TEXT PRIMARY KEY CHECK (id ~ '^btask_[0-9A-HJKMNP-TV-Z]{26}$'), -- btask_<ULID>
  suite_id TEXT NOT NULL REFERENCES benchmark_suites(id) ON DELETE CASCADE,
  task_slug TEXT NOT NULL, position INT NOT NULL CHECK (position >= 0),
  title TEXT NOT NULL, prompt TEXT NOT NULL, success_criteria TEXT NOT NULL,
  tags JSONB NOT NULL DEFAULT '[]'::jsonb,
  starting_repo_refs JSONB NOT NULL DEFAULT '[]'::jsonb,
  task_sha256 TEXT NOT NULL CHECK (task_sha256 ~ '^[0-9a-f]{64}$'),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (suite_id, task_slug)
);

CREATE TABLE IF NOT EXISTS benchmark_runs (              -- BỔ SUNG (B1)
  id TEXT PRIMARY KEY CHECK (id ~ '^brun_[0-9A-HJKMNP-TV-Z]{26}$'), -- brun_<ULID>
  workspace_id TEXT NOT NULL, factory_id TEXT NOT NULL,
  definition_snapshot_id TEXT NOT NULL,
  suite_id TEXT NOT NULL REFERENCES benchmark_suites(id), suite_slug TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'queued'
         CHECK (status IN ('queued','running','scoring','completed','failed','cancelled')),
  params JSONB NOT NULL,                                  -- configurations, scorers, repetitions, max_parallel...
  trials_total INT NOT NULL CHECK (trials_total > 0),
  budget_usd NUMERIC(12,4) NOT NULL CHECK (budget_usd >= 0),
  judge_budget_usd NUMERIC(12,4) NOT NULL CHECK (judge_budget_usd >= 0),
  run_cost_tenths BIGINT NOT NULL DEFAULT 0 CHECK (run_cost_tenths >= 0),
  judge_cost_tenths BIGINT NOT NULL DEFAULT 0 CHECK (judge_cost_tenths >= 0),
  idempotency_key TEXT, created_by TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), started_at TIMESTAMPTZ, completed_at TIMESTAMPTZ,
  error_code TEXT, error_message TEXT
);
CREATE UNIQUE INDEX IF NOT EXISTS benchmark_runs_idem_uq
  ON benchmark_runs (workspace_id, factory_id, idempotency_key) WHERE idempotency_key IS NOT NULL;

CREATE TABLE IF NOT EXISTS benchmark_trials (
  id TEXT PRIMARY KEY CHECK (id ~ '^trial_[0-9A-HJKMNP-TV-Z]{26}$'), -- trial_<ULID>
  benchmark_run_id TEXT NOT NULL REFERENCES benchmark_runs(id) ON DELETE CASCADE,
  suite_id TEXT NOT NULL REFERENCES benchmark_suites(id),
  task_id TEXT NOT NULL REFERENCES benchmark_tasks(id),
  configuration_name TEXT NOT NULL, repetition INT NOT NULL CHECK (repetition >= 1),
  status TEXT NOT NULL DEFAULT 'queued'
         CHECK (status IN ('queued','dispatching','running','blocked','completed','failed','cancelled')),
  run_id TEXT, work_item_id TEXT, task_budget_task_id TEXT,
  cost_tenths BIGINT NOT NULL DEFAULT 0 CHECK (cost_tenths >= 0),
  judge_cost_tenths BIGINT NOT NULL DEFAULT 0 CHECK (judge_cost_tenths >= 0),
  duration_ms BIGINT, correctness_classification TEXT, correctness_passed BOOLEAN,
  correctness_score NUMERIC(4,3) CHECK (correctness_score >= 0 AND correctness_score <= 1),
  error_code TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), started_at TIMESTAMPTZ, completed_at TIMESTAMPTZ,
  UNIQUE (benchmark_run_id, task_id, configuration_name, repetition)
);
CREATE INDEX IF NOT EXISTS benchmark_trials_run_idx ON benchmark_trials (benchmark_run_id, status);

COMMIT;
