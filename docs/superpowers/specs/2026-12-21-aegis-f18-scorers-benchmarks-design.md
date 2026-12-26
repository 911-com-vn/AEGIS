# F18 — Scorers + Benchmarks (LLM-as-a-judge & đo hiệu quả factory)

> **Ngày:** 2026-12-21 · **Spec-Rev:** `2026-12-25` · **Impl-Rev:** `2026-12-25` · **Phase:** F18 · **Phụ thuộc:** F15 (definition), F16 (work item/stage run), F17 (worker dispatch)
> **✅ Deltas đã implement (Pending Deltas: none):** v1 (`0019_scorers_benchmarks.sql`) + đã nối vào gateway (2026-12-25):
> - **F18-Δ1:** run kết thúc (và work item kết thúc qua gate) tự xếp hàng chấm điểm; lượt foreman chỉ tính cho scorer kiểu task.
> - **F18-Δ2:** mỗi trial là một work item `source=benchmark`, model theo cấu hình; quét định kỳ thu kết quả và gửi trial tiếp theo.
> - **F18-Δ3:** `__correctness__` do judge chấm theo `successCriteria`.
> - **Chưa làm:** `startingRepoRefs` chưa được checkout; override `runner`/`branch`/`harness`/`x-aegis` làm trial fail `benchmark_override_unsupported`.
> **Contract anchor:** [spec index](./2026-12-21-aegis-software-factory-spec-index.md) (§3.1, §3.3, §3.7, §3.10)
> **Migration:** `db/migrations/0019_scorers_benchmarks.sql` (up-only, 1 transaction — R7)
> **Trạng thái:** ✅ Implemented (v1 — shipped `0019_scorers_benchmarks.sql`).
> **Chuẩn tham chiếu:** Open Factory Spec v0.2.0 — `schemas/scorer.schema.json`, `schemas/benchmark-suite.schema.json`, `schemas/benchmark-task.schema.json`, `docs/scorers.md`, `docs/benchmarks.md`.

## 1. Mục tiêu & quyết định
### 1.1 Mục tiêu
1. Đo chất lượng work item **liên tục** bằng LLM-as-a-judge theo rubric khai báo trong definition (`scorers/<slug>/scorer.md`), trên đúng target `workers` / `stages` / `scopeMode: task`.
2. Chấm **sau khi run terminal**, có sampling, có ngân sách, idempotent; lỗi judge **không** ảnh hưởng run.
3. Chạy **benchmark** trên task cố định (repo pin SHA) để so sánh cấu hình (`model`/`harness`/`runner`/`branch`) về **chất lượng + cost + thời gian**, có report theo configuration/task.
4. Tương thích Open Factory Spec v0.2.0 100%: field chuẩn giữ nguyên; mọi thứ AEGIS thêm nằm trong `x-aegis` / `x-aegis-*` (D1).

**Non-goals:** dashboard UI đầy đủ (F20 metrics), self-improvement (F20), sửa definition (F15), harness/engine mới (F17), multi-repo ngoài spec.

### 1.2 Quyết định khóa áp vào F18
| ID | Áp dụng |
|---|---|
| D1 | Validate scorer/benchmark đúng JSON Schema v0.2.0; field lạ ngoài `x-` → reject; definition không có `x-aegis` vẫn chạy với default an toàn. |
| D4 | Judge khai báo `provider/model/route` qua `x-aegis.judge` (scorer) + `x-aegis.judgeDefaults` (factory); `scorerDefaults.model` chuẩn vẫn dùng được. Budget judge bắt buộc: F18 bảo đảm bằng chain F15 + default env (`AEGIS_SCORER_BUDGET_USD`) + `SetLimit` trước khi gọi; trừ vào task budget prefix `scor:`. |
| D7 | Scoring **advisory**: không mở gate, không cấp quyền merge, không đổi WorkItem state. Kết quả ghi audit ledger (hash-chain). Credential provider ở gateway env, không nhét vào definition. |
| D2/D3 | Judge đọc **definition snapshot bất biến** của work item (`definition_snapshot_id`); không đọc definition live. Benchmark chốt suite/task snapshot tại thời điểm launch. |
| D6 | Benchmark có thể override runner qua `x-aegis.runner`; dispatch dùng đúng runner matching của F17. |

### 1.3 Bổ sung ngoài anchor (nêu rõ)
| # | Bổ sung | Lý do |
|---|---|---|
| B1 | Bảng `benchmark_runs` (prefix `brun_`) | Anchor chỉ có suite/task/trial; route `POST .../runs` + `GET /benchmarks/runs/{id}` cần entity cho một lần launch (params, status, tổng cost). |
| B2 | Scorer nội bộ `__correctness__` (built-in) | Mỗi trial phải chấm theo `successCriteria`; không xung đột slug người dùng (slug `correctness` vẫn hợp lệ theo spec). |
| B3 | Extension keys: `x-aegis.judge`, `x-aegis.judgeDefaults`, `x-aegis.evaluation`, config `x-aegis.runner`/`x-aegis.branch` | D4 + benchmark runner/branch. |
| B4 | Route optional: `POST /api/v1/scorers/{slug}/results` (chấm on-demand), `POST /api/v1/benchmarks/runs/{id}/cancel` | Test rubric cho judge; huỷ benchmark tốn tiền. |
| B5 | `scorer_results.budget_task_id`; task budget prefix `scor:` | Tách background/judge spend khỏi `tsk_` (F20 metrics). |
| B6 | *(Bổ sung 2026-12-22)* Hybrid Rubric Evaluator (`x-aegis.evaluator`: `llm`\|`deterministic`) | Theo kiến trúc Microsoft Improvement Loop: tiêu chí khách quan (regex, JSON schema, exit code, policy compliance) kiểm tra bằng mã (0 token, 100% deterministic); tiêu chí định tính mới gọi LLM judge. |
| B7 | *(Bổ sung 2026-12-22)* Trace → Golden Dataset Promotion (`POST /api/v1/factories/{id}/benchmarks/{suite}/tasks/promote`) | Chuyển nhanh một run/work item thất bại ngoài production thành ca kiểm thử trong *golden dataset* (pin 40-hex SHA + redacted prompt + draft `successCriteria`). |
| B8 | *(Bổ sung 2026-12-22)* Ephemeral DB Practice Clone (`x-aegis.evaluation.practiceClone`) & Candidate Diff Mode (`candidate_definition_snapshot_id`/`proposal_id`) | Cho phép trial chạy migration/SQL thật trên bản clone tạm (bảo vệ DB chính) và hỗ trợ F20 chạy so sánh `baseline` vs `candidate` (trả `delta` + `regressions[]`). |

## 2. Phạm vi
**Trong:** migration 0019; validate + compile scorer/benchmark definition (hook F15); sampling + terminal trigger; judge route client + worker Asynq; budget charge; scorer_results store; benchmark_run/trial orchestrator (song song có giới hạn); report aggregation; 5 route §3.7 + 2 optional; 6 default scorer templates (optional); audit + tests + rules.

**Ngoài:** F20 (metrics/self-improvement/dashboard), UI console đầy đủ, auto-tuning thresholds, embedding similarity, confidence interval thống kê (chỉ mô tả mẫu), judge chạy trong node-daemon sandbox (F18 judge là gateway call, không tool).

## 3. Mô hình dữ liệu — `0019_scorers_benchmarks.sql`
Bảng (anchor §3.6): `scorer_results`, `benchmark_suites`, `benchmark_tasks`, `benchmark_trials` + bổ sung `benchmark_runs`.
Prefix: `scor_`, `bench_`, `btask_`, `trial_` (anchor §3.3), `brun_` (bổ sung).
Quy ước: không FK chéo sang bảng F15–F17 (chỉ giữ ID; tránh coupling thứ tự migration); FK nội bộ F18 dùng ON DELETE CASCADE.

```sql
-- 0019_scorers_benchmarks.sql — F18. Up-only, one transaction (R7). Không sửa migration đã ship.
CREATE TABLE IF NOT EXISTS scorer_results (
  id                      TEXT PRIMARY KEY,                    -- scor_<ULID>
  workspace_id            TEXT NOT NULL,
  factory_id              TEXT NOT NULL,
  definition_snapshot_id  TEXT NOT NULL,                      -- fdef_...
  scorer_slug             TEXT NOT NULL,
  scorer_name             TEXT,
  scorer_sha256           TEXT NOT NULL,                      -- sha256(frontmatter + rubric) lúc chấm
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
  budget_task_id          TEXT NOT NULL,                      -- 'scor:...'
  budget_error            TEXT,
  sampled                 BOOLEAN NOT NULL DEFAULT TRUE,
  trigger                 TEXT NOT NULL DEFAULT 'auto' CHECK (trigger IN ('auto','manual','benchmark')),
  attempt                 INT NOT NULL DEFAULT 0,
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
  id TEXT PRIMARY KEY,                                    -- bench_<ULID>
  workspace_id TEXT NOT NULL, factory_id TEXT NOT NULL,
  definition_snapshot_id TEXT NOT NULL,
  suite_slug TEXT NOT NULL, name TEXT NOT NULL, description TEXT,
  target_kind TEXT NOT NULL CHECK (target_kind IN ('worker','stage','task')),
  target_ref TEXT,                                        -- worker/stage name; NULL nếu task
  suite_sha256 TEXT NOT NULL, manifest JSONB NOT NULL,     -- configurations, correctnessScorer, task slugs
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (definition_snapshot_id, suite_slug)
);

CREATE TABLE IF NOT EXISTS benchmark_tasks (
  id TEXT PRIMARY KEY,                                    -- btask_<ULID>
  suite_id TEXT NOT NULL REFERENCES benchmark_suites(id) ON DELETE CASCADE,
  task_slug TEXT NOT NULL, position INT NOT NULL,
  title TEXT NOT NULL, prompt TEXT NOT NULL, success_criteria TEXT NOT NULL,
  tags JSONB NOT NULL DEFAULT '[]', starting_repo_refs JSONB NOT NULL DEFAULT '[]',
  task_sha256 TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (suite_id, task_slug)
);

CREATE TABLE IF NOT EXISTS benchmark_runs (              -- BỔ SUNG (B1)
  id TEXT PRIMARY KEY,                                    -- brun_<ULID>
  workspace_id TEXT NOT NULL, factory_id TEXT NOT NULL,
  definition_snapshot_id TEXT NOT NULL,
  suite_id TEXT NOT NULL REFERENCES benchmark_suites(id), suite_slug TEXT NOT NULL,
  status TEXT NOT NULL DEFAULT 'queued'
         CHECK (status IN ('queued','running','scoring','completed','failed','cancelled')),
  params JSONB NOT NULL,                                  -- configurations, scorers, repetitions, max_parallel...
  trials_total INT NOT NULL, budget_usd NUMERIC(12,4) NOT NULL, judge_budget_usd NUMERIC(12,4) NOT NULL,
  run_cost_tenths BIGINT NOT NULL DEFAULT 0, judge_cost_tenths BIGINT NOT NULL DEFAULT 0,
  idempotency_key TEXT, created_by TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), started_at TIMESTAMPTZ, completed_at TIMESTAMPTZ,
  error_code TEXT, error_message TEXT
);
CREATE UNIQUE INDEX IF NOT EXISTS benchmark_runs_idem_uq
  ON benchmark_runs (workspace_id, factory_id, idempotency_key) WHERE idempotency_key IS NOT NULL;

CREATE TABLE IF NOT EXISTS benchmark_trials (
  id TEXT PRIMARY KEY,                                    -- trial_<ULID>
  benchmark_run_id TEXT NOT NULL REFERENCES benchmark_runs(id) ON DELETE CASCADE,
  suite_id TEXT NOT NULL REFERENCES benchmark_suites(id),
  task_id TEXT NOT NULL REFERENCES benchmark_tasks(id),
  configuration_name TEXT NOT NULL, repetition INT NOT NULL CHECK (repetition >= 1),
  status TEXT NOT NULL DEFAULT 'queued'
         CHECK (status IN ('queued','dispatching','running','blocked','completed','failed','cancelled')),
  run_id TEXT, work_item_id TEXT, task_budget_task_id TEXT,
  cost_tenths BIGINT NOT NULL DEFAULT 0, judge_cost_tenths BIGINT NOT NULL DEFAULT 0,
  duration_ms BIGINT, correctness_classification TEXT, correctness_passed BOOLEAN,
  correctness_score NUMERIC(4,3), error_code TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), started_at TIMESTAMPTZ, completed_at TIMESTAMPTZ,
  UNIQUE (benchmark_run_id, task_id, configuration_name, repetition)
);
CREATE INDEX IF NOT EXISTS benchmark_trials_run_idx ON benchmark_trials (benchmark_run_id, status);
```
**Invariants (DB-level):**
- Chỉ một `is_current` cho mỗi `(factory_id, scorer_slug, subject_kind, subject_id)` — rescore manual đặt row cũ `is_current=false` + `supersedes_id`.
- `succeeded` ⇔ có label/score/passed; `unknown` ⇒ cả ba NULL (fallback an toàn, F20 chỉ coi `passed=false` là failure).
- `dedupe_key` = `sha256(factory_id|scorer_slug|subject_kind|subject_id|scorer_sha256|definition_snapshot_id)` cho auto; manual/benchmark dùng ULID riêng. Insert `ON CONFLICT (dedupe_key) DO NOTHING` → idempotency.
- `cost_tenths` là chi phí judge (tenths of cents); `budget_task_id` luôn bắt đầu `scor:` (bảng dưới).

## 4. Definition contract (Open Factory Spec v0.2.0 + x-aegis)
### 4.1 `scorers/<slug>/scorer.md`
Frontmatter + Markdown body (rubric) do F15 loader parse; F18 validate theo `scorer.schema.json` và biên dịch. Field mapping:

| Field (spec) | Kiểu | F18 dùng thế nào |
|---|---|---|
| `name` (required) | string | display name, unique toàn factory; result lưu `scorer_name`. |
| `description` | string | mô tả; không gửi judge. |
| `workers` \| `stages` \| `scopeMode` | one-of | target. `stages` cần blueprint; `scopeMode` const `task`; field trong schema là **`scopeMode`** (không phải `scope_mode`). |
| `labels[]` | ≥2, unique `value`, `score`∈[0,1] | classification judge được phép trả; ≥1 label ≥ passingScore, ≥1 < passingScore. |
| `passingScore` | number [0,1] | `passed = score >= passingScore`. |
| `samplingRate` | 0–100, default 100 | % run eligible được chấm tự động (0 tắt). |
| `output` | enum `classification` | only form F18 hỗ trợ. |
| `model`, `runner`, `secrets`, `mcpServers`, `extends` | spec | `extends` xử lý ở F15; `model` → judge model nếu không có `x-aegis.judge`; `runner`/`secrets`/`mcpServers` được validate nhưng **không dùng** ở v1 (judge là gateway LLM call không tool, không sandbox — compat note). |
| `x-aegis.judge` | `{provider, model, route}` optional | BỔ SUNG B3; override judge model/route (D4). |
| `x-aegis.evaluator` | object `{mode: "llm" \| "deterministic", rules?: []}` (canonical, đồng bộ F15 `xaegis.go` + F18 `eval/validate.go`; default `mode = "llm"` nếu bỏ qua) | BỔ SUNG B6; khi `mode: deterministic`, `rules[]` là mảng bắt buộc, chạy mã kiểm tra (`regex_match`, `json_schema`, `exit_code`, `required_artifact`) trực tiếp trên gateway, 0 chi phí LLM (`cost_tenths = 0`), kết quả vẫn map ra `labels[]`/`passingScore`. Scalar `evaluator: deterministic` + `rules[]` ở bản nháp đầu đã bị thay bởi object này (chốt 2026-12-23). |

Rubric (body) gửi judge cùng transcript; body rỗng chỉ hợp lệ khi `extends` (theo spec).

### 4.2 Judge declaration & resolution (D4)
```yaml
# factory.yaml
scorerDefaults:
  model: claude-haiku-4-5          # chuẩn Open Factory Spec
x-aegis:
  judgeDefaults:                    # B3 — default cho mọi scorer
    provider: anthropic
    model: claude-haiku-4-5
    route: judge-default
  scorerBudget: { maxUsdPerTask: 0.50 }   # shape Budget (F15) — default judge budget
  evaluation:
    benchmarkBudgetUsd: 10          # default nếu POST .../runs không truyền budget_usd
    maxParallel: 4                  # trial song song / benchmark run
    practiceClone:                  # B8 — bản sao DB thực hành (optional, default false)
      enabled: false
      templateDb: aegis_bench_tpl   # Postgres template DB / CoW snapshot; tạo & huỷ per trial
```
```yaml
# scorers/code-quality/scorer.md frontmatter
x-aegis:
  judge: { provider: anthropic, model: claude-haiku-4-5, route: judge-default }
```
**Thứ tự resolve** (ô đầu tiên có giá trị): (1) `scorer.x-aegis.judge`; (2) `factory.x-aegis.judgeDefaults`; (3) `scorer.model`/`scorerDefaults.model` + `AEGIS_EVAL_JUDGE_DEFAULT_ROUTE` + provider của route; (4) route khai báo `model` trùng model chuẩn. `route` là tên trong registry gateway (env `AEGIS_EVAL_JUDGE_ROUTES` — JSON: `{name: {provider, base_url, api_key_env, model, timeout_ms, max_output_tokens, input_usd_per_mtok, output_usd_per_mtok}}`); `provider` phải khớp route (`judge_provider_route_mismatch`).
- **Judge budget (D4):** chain F15: `scorer.x-aegis.budget.maxUsdPerTask` → `factory.x-aegis.scorerBudget.maxUsdPerTask` → `factory.x-aegis.evaluation.scorerBudgetUsd` → env `AEGIS_SCORER_BUDGET_USD` (default 0.50 USD). F15 chỉ validate shape (`E0516`/`E0517`); thiếu hết → warning `W0305_SCORER_BUDGET_DEFAULTED`; F18 luôn bảo đảm limit bằng default env + `SetLimit` trước khi gọi judge (D4 không vỡ).
- Không resolve được → runtime flag `judge_unresolved` (definition vẫn load theo D1); scorer `enabled=false`; auto bỏ qua; manual → 422 `judge_unresolved`; `GET .../scorers` trả `judge.resolved=false`.
- Route hết hiệu lực (config đổi) → mỗi lần chạy resolve lại; mất → `unknown` + `judge_route_unavailable`.

### 4.3 Bộ 6 scorer mặc định (optional — template cho managed factory)
Warp-compatible; **không tự thêm vào definition Git**. `samplingRate: 10` (Warp generated defaults); score/pass gợi ý; judge theo `judgeDefaults`.

| slug | Target (blueprint) | Câu hỏi judge | Labels (score) — pass |
|---|---|---|---|
| `code-quality` | stage `implement` | Diff merge-ready, bám convention, có test evidence? | `clean` 1.0 / `needs_work` 0.5 / `block` 0.0 — 0.8 |
| `efficiency` | workers foreman, lifecycle | Có bước thừa, đọc lại context, vòng lặp lãng phí? | `efficient` 1.0 / `wasteful` 0.0 — 1.0 |
| `task-compliance` | workers foreman, lifecycle | Có làm đúng yêu cầu ban đầu (không thiếu/lệch scope)? | `compliant` 1.0 / `partial` 0.5 / `noncompliant` 0.0 — 1.0 |
| `procedure-compliance` | workers foreman, lifecycle | Có theo quy trình blueprint (test, plan, gate, evidence)? | `compliant` 1.0 / `partial` 0.5 / `noncompliant` 0.0 — 1.0 |
| `verbosity` | workers foreman, lifecycle | Output có ngắn gọn, không lan man? | `concise` 1.0 / `verbose` 0.0 — 1.0 |
| `stage-transition-compliance` | workers foreman, lifecycle | Chuyển stage có đúng evidence/điều kiện transition? | `compliant` 1.0 / `noncompliant` 0.0 — 1.0 |

(Target cột blueprint theo Warp; nếu definition không có worker tên `foreman`/`lifecycle` thì template trỏ worker tương ứng khi tạo factory managed.)

### 4.4 `benchmarks/<suite-slug>/suite.yaml` + `tasks/<task-slug>.yaml`
| Field (spec) | F18 |
|---|---|
| `name`, `description` | name unique toàn factory; description. |
| `worker` \| `stage` \| `scopeMode: task` | exactly one; `stage` cần blueprint. |
| `configurations[]` | ≥1; name unique; `workers[]` override `worker` + (`model` XOR `harness{type,model,auth}`); mọi worker phải tồn tại trong `workers/`. |
| `tasks[]` | list slug 1:1 với file `tasks/<slug>.yaml`; thiếu/thừa → validation error. |
| `correctnessScorer` | `{model?, runner?}` override judge correctness (không phải worker). |
| task: `title`, `prompt`, `successCriteria` | required; `successCriteria` → built-in `__correctness__`; `prompt` → dispatch. |
| task: `tags[]`, `startingRepoRefs[]` | refs dạng `host:owner/repo@<40-hex>` hoặc object `{codeForge, owner, repo, ref}`; **đúng 40 hex**; trial checkout đúng SHA. |
| config `x-aegis.runner` | B3 — runner label/name (D6); dispatch qua F17. |
| config `x-aegis.branch` | B3 — git ref definition repo (F15 git-backed): dùng **toàn bộ definition** tại branch đó; **không kết hợp** `model`/`harness` override (reject `E0531_BENCHMARK_BRANCH_OVERRIDES`, như Warp). |

Harness `type` map sang engine id của engine matrix (`node-daemon/executors/engine_matrix.mjs`): `claude-code`→`claude`, `codex`→`codex`, …; không map được → `E0527_HARNESS_UNSUPPORTED` (F17).

### 4.5 Validation errors — dùng mã canonical F15 (không có bộ mã riêng)
`E0511_SCORER_TARGET_COUNT` (scorer target ≠1), `E0512_SCORER_LABELS`, `E0513_BENCHMARK_TARGET_COUNT`, `E0514_BENCHMARK_REPO_SHA`, `E0516_SCORER_BUDGET_INVALID` / `E0517_BUDGET_BOUNDS`, `E0509_MODEL_HARNESS_XOR` / `E0519_HARNESS_CONFLICT`, `E0401_REF_WORKER_MISSING` / `E0402_REF_RUNNER_MISSING` / `E0406_REF_SCORER_TARGET`, `E0407_BENCHMARK_TASK_SET`, `E0527_HARNESS_UNSUPPORTED`, `E0303_XAEGIS_UNKNOWN_KEY` / `E0304_EXTENSION_SHAPE`; warning `W0305_SCORER_BUDGET_DEFAULTED`.
F18 đề xuất thêm 3 mã mới (nhờ F15 bổ sung bảng canonical): `E0530_BENCHMARK_CONFIG_INVALID` (config trùng tên/không override), `E0531_BENCHMARK_BRANCH_OVERRIDES` (`branch` + `model`/`harness` override), `E0532_SCORER_RUBRIC_MISSING` (rubric rỗng, không `extends`). Lỗi runtime lowercase (`judge_unresolved`, `judge_route_unavailable`, …) là API error code, không phải mã validator.

## 5. Luồng xử lý
### 5.1 Chấm điểm on-terminal (auto)
1. **Trigger:** F16 gọi `StageTerminalHook` (sau claim `stage_runs` terminal + commit + `stage.completed` + `Advance`; F16 §7.6/§10) → F18 `eval.OnRunTerminal(ev)`; backstop: `RunEventListener` trong `cmd/gateway/nats_consumer.go` (sau `runStore.SetRecord` + observer) cho `normalizeType(type) ∈ {completed, finished, failed, orphaned, cancelled}` (cùng tập `budget.isTerminal`). Hook **non-blocking, nuốt lỗi**: enqueue lỗi không được làm hỏng consumer hay run. Run chưa terminal → không có scorer_result.
2. **Resolve context:** `RunContextResolver.Resolve(runID)` → `{factory_id, work_item_id, stage_run_id, stage, worker_slug, definition_snapshot_id, state}` từ `stage_runs` join `work_items` (F16: `worker_slug = stage_runs.worker`, `definition_snapshot_id = work_items.definition_snapshot_id` = cùng giá trị `fdef_...`). Không resolve được (run ngoài factory) → bỏ qua. Benchmark trial (run có `trial_id`) → **không** chạy auto sampling; scoring do benchmark điều khiển.
3. **Eligibility (theo snapshot của work item):**
   - `workers`: `worker_slug ∈ workers` cho mỗi stage_run terminal của worker đó.
   - `stages`: `stage ∈ stages` cho mỗi stage_run terminal của stage đó.
   - `scopeMode: task`: **một** lần cho work item khi `work_item.state ∈ {done, failed, cancelled}` (toàn logical task tree); `target_kind='task'`, `subject_kind='work_item'`, `subject_id=work_item_id`, `run_id=NULL`.
4. **Sampling:** `bucket = FNV1a64(factory_id + "|" + scorer_slug + "|" + subject_id) mod 10000`; sampled iff `bucket < round(samplingRate × 100)`. Deterministic → tick/retry/replay nhất quán; 0 = tắt, 100 = luôn. Manual/benchmark bỏ qua sampling.
5. **Tạo row + enqueue:** `INSERT scorer_results(... status='queued', trigger='auto', sampled=true, dedupe_key=...) ON CONFLICT (dedupe_key) DO NOTHING RETURNING id`; nếu có row → enqueue Asynq `scorer:judge` (queue `eval`, `TaskID=scorer_result_id`, `MaxRetry(3)`).
6. **Backstop:** `eval:tick` mỗi phút (pattern F13 `automation.Tick`, wire trong `cmd/gatewayd/main.go`): (a) quét `stage_runs` terminal chưa có current result cho scorer eligible → tạo+enqueue (chống mất event khi gateway restart); (b) re-enqueue row `queued`/`running` quá `lease_expires_at`; (c) advance benchmarks. Tick lỗi chỉ log.

### 5.2 Judge worker — `scorer:judge` (gateway Asynq worker)
- **Ai chạy:** Asynq server riêng trong `cmd/gatewayd` (queue `eval`, concurrency `AEGIS_EVAL_CONCURRENCY`, default 4) → handler `internal/factory/eval/runner`. **Không** phải agent run, **không** qua node-daemon, **không** dùng `DispatchTask`. `internal/queue/scheduler.go` là dispatch cho run; judge job dùng pattern Asynq của F13.
- **Claim:** `UPDATE scorer_results SET status='running', attempt=attempt+1, lease_expires_at=now()+interval '5 minutes' WHERE id=$1 AND (status='queued' OR (status='running' AND lease_expires_at < now())) AND attempt < 3 RETURNING *`. Không claim được → nếu terminal thì no-op (idempotent delivery).
- **Prompt:** system = rubric (body) + danh sách label hợp lệ + yêu cầu trả JSON đúng schema; user = transcript đã **scrub secret** (`node-daemon/secret_scrub.mjs` semantics) trong delimiter data-untrusted. Transcript = `stage_runs.output_text` (64 KiB tail) + `output_json` + run events (ring `stream.Hub` 2000 event / `node-daemon/event_buffer.mjs` JSONL); cắt tối đa `max_input_tokens` (mặc định 60k), ghi cờ truncated vào reasoning prefix. Judge **không có tool**.
- **Output validation:** JSON `{classification, reasoning}`; `classification` phải ∈ labels. Không hợp lệ → retry; hết retry → `unknown` (`judge_invalid_output`).
- **Retry:** tối đa 3 lần (attempt 1..3; claim chỉ khi `attempt < 3`); lỗi 429/5xx/timeout → trả error cho Asynq retry; 4xx auth → non-retryable (`judge_auth`). Timeout mỗi lần = route.timeout_ms (default 120000). Hết → `status='unknown'`, `completed_at=now()`, `error_code`.
- **Budget (bắt buộc):** trước khi gọi, resolve `budget_task_id = 'scor:' + work_item_id` (hoặc `'scor:' + run_id` nếu không có; benchmark `'scor:brun:' + benchmark_run_id`). `SetLimit` lần đầu (first-writer-wins như `http_router.go:230`) = chain D4: `scorer.x-aegis.budget.maxUsdPerTask` → `factory.x-aegis.scorerBudget.maxUsdPerTask` → `factory.x-aegis.evaluation.scorerBudgetUsd` → env `AEGIS_SCORER_BUDGET_USD` (default 0.50 USD; thiếu hết config → `W0305_SCORER_BUDGET_DEFAULTED`; F18 luôn bảo đảm có limit). Nếu `spent + 10 > limit` (biên an toàn 10 tenths) → `unknown` `budget_exhausted`, không gọi judge. Sau khi gọi: cost = `ceil(tokens × giá route)` (tenths); `TryCharge(ctx, budget_task_id, costTenths)`; nếu `ErrBudgetExceeded` → vẫn giữ `succeeded` (bằng chứng đã có), đặt `budget_error='exceeded'`, audit, chặn mọi judge call sau trên budget task đó. Không đụng `tsk_` của run.
- **Success:** `classification`, `score=label.score`, `passed = score >= passingScore`; lưu `reasoning` (feedback cho F20), tokens, cost, judge provider/model/route; `is_current=true`; row cũ (nếu manual rescore) `is_current=false`. Audit `scorer.evaluated` (outcome classification) vào ledger; **không** ghi `work_item_events` (không thêm event type ngoài anchor).
- **Failure isolation:** mọi lỗi judge → chỉ `scorer_results.status='unknown'`, run/work item state **không đổi**; không exception nào thoát khỏi hook/consumer.

### 5.3 Benchmark: launch → trials → scoring → report
1. **Sync:** khi F15 apply/sync definition, F18 `SyncBenchmarks(snapshot)` compile mọi suite/task → upsert `benchmark_suites`+`benchmark_tasks` theo `(definition_snapshot_id, suite_slug)` (idempotent, sha256).
2. **POST .../runs:** validate suite/configs/scorers/repetitions/budget; `__correctness__` luôn thêm; snapshot params; tạo `benchmark_runs` (status `queued`) + toàn bộ `benchmark_trials` (`queued`) trong 1 tx; idempotency `(workspace, factory, idempotency_key)` → replay 200. Trả 202 `{id: brun_, status: queued, trials_total}`. Enqueue `benchmark:launch` (Asynq queue `eval`).
3. **Launch/advance:** mỗi trial = một run thật đi qua F16 (điểm tắc `queue.Enqueue`/`DispatchTask`) → work item `source='benchmark'`, `source_ref {benchmark_run_id, trial_id}` (F16 đã thêm allowlist), `definition_snapshot_id`, `idempotency_key='trial:<trial_id>'`, `budget_usd = budget_usd / trials_total`: **stage** → `start_stage=<stage>` (leaf, kể cả nested); **task** → không `start_stage` (entry thường, foreman toàn tree); **worker** → `start_stage` của stage **đầu tiên theo document order** có `stages[stage].worker == <worker>`, không có → 422 `benchmark_worker_no_stage` (F16 chấp nhận mapping này, không thêm `start_worker`). Trial lưu `work_item_id` + `task_budget_task_id = work_item.budget_task_id` (tsk_) + `run_id`. **Song song có trần:** `max_parallel` (default 4, 1..16) trial `running` mỗi brun; trial `queued` → claim `dispatching` atomic → dispatch → `running`. Trial terminal → hook cập nhật `benchmark_trials` từ run terminal (run status → trial status; `blocked` giữ nguyên nhưng vẫn chấm evidence). Khi còn slot → dispatch tiếp. Chờ trial terminal → chấm: correctness + scorer được chọn (trigger `benchmark`, `subject_kind='trial'`, `subject_id=trial_id`, `trial_id=...`, `run_id=...`); mọi trial terminal + mọi scorer terminal → `benchmark_runs.status='completed'`.
4. **Repo pin & DB Practice Clone (B8):** trial checkout đúng `startingRepoRefs` SHA (worktree lease F17/F8); SHA sai → validation error trước launch; không bao giờ dùng branch head. Khi `x-aegis.evaluation.practiceClone.enabled = true`, trial orchestrator tạo bản sao DB tạm (`aegis_trial_<trial_id>` từ `templateDb`/CoW snapshot), inject `AEGIS_PRACTICE_DB_URL` cho trial và `DROP DATABASE` ngay khi trial terminal (kể cả failed/cancelled) để không chạm DB thật.
5. **Candidate Diff Mode (cho F20 Regression Gate):** khi `POST .../runs` truyền `candidate_definition_snapshot_id` hoặc `proposal_id` (kèm `baseline_definition_snapshot_id`), benchmark chạy song song 2 cấu hình `baseline` và `candidate` trên cùng bộ golden tasks/SHA và tính khối `delta` (`pass_rate_delta`, `avg_score_delta`, `cost_delta_tenths`, `duration_delta_ms`, `regressions[]` = các task pass ở baseline nhưng fail ở candidate).
5. **Budget:** `budget_usd` bắt buộc (hoặc `x-aegis.evaluation.benchmarkBudgetUsd`); mỗi trial = work item riêng với `budget_usd / trials_total` (làm tròn xuống, tối thiểu 1 tenth) — F16 `SetLimit` cho `work_items.budget_task_id` (`tsk_`); F18 lưu `benchmark_trials.task_budget_task_id`; `judge_budget_usd` (optional, default `AEGIS_SCORER_BUDGET_USD`) → `scor:brun:<id>`; `task_budget.spent` là nguồn cost thật; tổng cost lưu `benchmark_runs.run_cost_tenths`/`judge_cost_tenths` (report; metrics F20 lấy `task_budget` — F20-D6). Hết budget → trial `blocked` (`budget_exhausted`), chấm evidence nếu có.
6. **Báo cáo:** `GET /benchmarks/runs/{id}` tổng hợp từ trials + scorer_results — xem §6.5. `pass_rate = passed / scored` (chỉ `succeeded`); `unknown` đếm riêng, không tính pass, không tính fail; **không** impute.
7. **Cancel:** option B4: mark run `cancelled`, trial `queued`→`cancelled`, gọi F16 cancel cho trial `running` (dùng `router.EmitRunCancel` pattern), không chấm thêm.

## 6. API contract (sau auth + audit; nhóm `/api/v1`)
Mọi route mount như `internal/router/automation_routes.go:35` (group + `auth.RequireBearerHandler` + `audit.RecordMiddlewareFor` — R1). Workspace check: `auth.PrincipalFrom(c)` → `HasWorkspaceAccess(ws)` (`internal/auth/identity.go:44`); không có quyền/không tồn tại → **404** (không lộ resource). Lỗi: `{"error":"<code>","message":"..."}`. List: `{"items":[...],"next_cursor":null}`. `created_at` RFC3339 UTC. File: `internal/router/factory_eval_routes.go`; đăng ký trong `cmd/gatewayd` cạnh `RegisterAutomationRoutes`.

### 6.1 `GET /api/v1/factories/{id}/scorers`
Query: `definition_snapshot_id` (optional; default active), `include_stats=true|false` (default false). 200:
```json
{"factory_id":"fac_...","definition_snapshot_id":"fdef_...","items":[{
  "slug":"code-quality","name":"Code Quality","description":"…",
  "target":{"kind":"stage","stages":["implement"],"workers":[]},
  "output":"classification",
  "labels":[{"value":"clean","score":1.0,"description":"…"},{"value":"block","score":0.0,"description":"…"}],
  "passing_score":0.8,"sampling_rate":10,"model":"claude-haiku-4-5",
  "judge":{"provider":"anthropic","model":"claude-haiku-4-5","route":"judge-default","resolved":true},
  "rubric_sha256":"…","enabled":true,
  "stats_24h":{"scored":32,"succeeded":30,"unknown":2,"passed":26,"pass_rate":0.867}
}]}
```
`stats_24h` chỉ có khi `include_stats=true`. Lỗi: 404 `factory_not_found`; 409 `definition_not_active` nếu factory chưa có active definition.

### 6.2 `GET /api/v1/scorers/{slug}/results`
Query bắt buộc `factory_id`; filter: `run_id`, `work_item_id`, `worker_slug`, `stage`, `trial_id`, `status`, `passed=true|false`, `trigger`, `current=true|false` (default true), `since`/`until` RFC3339, `limit` (1..200, default 50), `cursor`. 200:
```json
{"items":[{
  "id":"scor_01J…","factory_id":"fac_...","scorer_slug":"code-quality","scorer_name":"Code Quality",
  "target_kind":"stage","worker_slug":"implementer","stage":"implement","stage_run_id":"stgr_...",
  "work_item_id":"wi_...","run_id":"run_...","trial_id":null,
  "status":"succeeded","classification":"clean","score":1.0,"passed":true,"reasoning":"…",
  "judge":{"provider":"anthropic","model":"claude-haiku-4-5","route":"judge-default"},
  "cost":{"input_tokens":1234,"output_tokens":321,"tenths":42},
  "trigger":"auto","sampled":true,"attempt":1,"is_current":true,
  "created_at":"2026-12-21T10:00:00Z","completed_at":"2026-12-21T10:00:06Z"
}],"next_cursor":null}
```
`unknown`: `classification/score/passed = null`, `error_code` + `error_message`. Lỗi: 400 `factory_id_required`; 404 `factory_not_found` / `scorer_not_found`.

### 6.3 `GET /api/v1/factories/{id}/benchmarks`
Query optional `definition_snapshot_id`. 200: `items` = suite từ snapshot (kèm `tasks` slug, `configurations`, `correctness_scorer`, `latest_run`), `runs` = 20 benchmark run gần nhất của factory.
```json
{"factory_id":"fac_...","definition_snapshot_id":"fdef_...",
 "items":[{"slug":"implementation-bench","name":"Implementation Bench","target":{"kind":"worker","worker":"implementer"},
   "task_count":2,"tasks":["fix-webhook-idempotency","add-rate-limit"],
   "configurations":["control","sonnet-default"],
   "latest_run":{"id":"brun_...","status":"completed","created_at":"…"}}],
 "runs":[{"id":"brun_...","suite_slug":"implementation-bench","status":"completed","created_at":"…"}]}
```

### 6.4 `POST /api/v1/factories/{id}/benchmarks/{suite}/runs`
Header `Idempotency-Key` hoặc body `idempotency_key`. Body:
```json
{"definition_snapshot_id":"fdef_...","configurations":["control","sonnet-default"],
 "scorers":["code-quality","efficiency"],"repetitions":2,"max_parallel":4,
 "budget_usd":10.0,"judge_budget_usd":2.0,
 "candidate_definition_snapshot_id":null,"proposal_id":null}
```
Default: `configurations` = tất cả; `scorers` = [] (chỉ correctness); `repetitions` 1 (1..10); `max_parallel` = `evaluation.maxParallel` (1..16); `budget_usd` = `evaluation.benchmarkBudgetUsd` (nếu vẫn không có → 422 `budget_required`); `judge_budget_usd` = `AEGIS_SCORER_BUDGET_USD`.
202 `{"id":"brun_...","suite_slug":"...","status":"queued","trials_total":12,"configurations":[…],"scorers":["__correctness__","code-quality","efficiency"],"repetitions":2,"budget_usd":10.0,"judge_budget_usd":2.0,"created_at":"…"}` + `Location: /api/v1/benchmarks/runs/{id}`.
Idempotent replay → 200 cùng body + `"idempotent_replay":true`; cùng key khác params → 409 `idempotency_conflict`. Lỗi: 404 `factory_not_found`/`suite_not_found`; 422 `invalid_repetitions`/`invalid_max_parallel`/`unknown_configuration`/`scorer_inapplicable`/`budget_required`; 409 `definition_not_active`.

### 6.5 `GET /api/v1/benchmarks/runs/{id}`
200 (trials tối đa 200/trang; `trials_next_cursor`):
```json
{"id":"brun_...","suite":{"slug":"implementation-bench","name":"Implementation Bench"},"status":"completed",
 "definition_snapshot_id":"fdef_...",
 "params":{"configurations":["control","sonnet-default"],"scorers":["code-quality"],"repetitions":2,"max_parallel":4},
 "counts":{"trials_total":12,"queued":0,"running":0,"completed":11,"failed":1,"blocked":0,"cancelled":0},
 "cost":{"run_cost_tenths":12345,"judge_cost_tenths":2345,"total_tenths":14690},
 "configurations":[
  {"name":"sonnet-default","trials":6,
   "correctness":{"passed":5,"scored":6,"unknown":0,"pass_rate":0.833,"avg_score":0.833},
   "scorers":{"code-quality":{"passed":4,"scored":6,"unknown":0,"pass_rate":0.667,"avg_score":0.72}},
   "cost":{"total_tenths":12250,"avg_tenths_per_trial":2042},
   "duration":{"avg_ms":182000},
   "per_task":[{"task_slug":"fix-webhook-idempotency","trials":2,"correctness_pass_rate":1.0,"avg_cost_tenths":2100}]}
 ],
 "trials":[{"id":"trial_...","task_slug":"fix-webhook-idempotency","configuration":"sonnet-default","repetition":1,
   "status":"completed","run_id":"run_...","work_item_id":"wi_...","cost_tenths":2100,"judge_cost_tenths":320,
   "correctness_passed":true,"scores":{"__correctness__":{"classification":"pass","score":1.0,"passed":true},
     "code-quality":{"classification":"clean","score":1.0,"passed":true}}}],
 "started_at":"…","completed_at":"…"}
```
`pass_rate`/`avg_score` chỉ trên `succeeded`; `unknown` báo riêng (không phải fail). 404 `benchmark_run_not_found` (kể cả khác workspace).

### 6.6 Route bổ sung (optional — B4, B7)
- `POST /api/v1/scorers/{slug}/results` body `{factory_id, run_id}` → 202 `{scorer_result_id, status:"queued"}`; bỏ qua sampling, tạo `trigger='manual'`; run non-terminal → 409 `run_not_terminal`; judge unresolved → 422 `judge_unresolved`; rescore tạo row mới `supersedes_id` (row cũ `is_current=false`).
- `POST /api/v1/benchmarks/runs/{id}/cancel` → 200 `{id, status:"cancelled"}`; 409 `benchmark_not_cancellable` nếu đã terminal.
- `POST /api/v1/factories/{id}/benchmarks/{suite}/tasks/promote` *(B7 — human-only)* body `{work_item_id?, run_id?, scorer_result_id?, task_slug, title?}` → 201 `{task_slug, yaml, starting_repo_refs, draft_success_criteria}`: trích xuất trace thất bại thực tế (đã redact secret), pin đúng 40-hex commit SHA và gợi ý `successCriteria` từ `scorer_results.reasoning` để đưa vào *golden dataset* (tạo YAML sẵn cho PR hoặc managed definition; **không** sửa trực tiếp snapshot đang active).

### 6.7 MCP
**F18 không thêm MCP tool** (anchor §3.8: chỉ F15/F16 thêm tool). `internal/router/mcp_tools.go` + registry giữ nguyên; policy gate R13 không đổi. Judge là gateway-internal, không gọi MCP. Tool read-only cho kết quả có thể bổ sung sau (không thuộc scope F18).

## 7. Ma trận lỗi
| Tình huống | Xử lý |
|---|---|
| Judge timeout / 429 / 5xx | Asynq retry tối đa 3; hết → `unknown` `judge_timeout`/`judge_provider_error`; run không đổi |
| Judge trả label không khai báo / JSON hỏng | retry; hết → `unknown` `judge_invalid_output` |
| Judge 401/403 | không retry → `unknown` `judge_auth` |
| Route judge mất/không resolve | `unknown` `judge_route_unavailable` / auto skip + `judge_unresolved`; manual 422 |
| Hết budget judge | không gọi → `unknown` `budget_exhausted`; không tăng budget |
| Charge vượt trần (post-call) | giữ `succeeded`, `budget_error='exceeded'`, audit; chặn call sau |
| Run event terminal bị mất / gateway restart | `eval:tick` quét `stage_runs` terminal chưa có result + re-enqueue lease hết hạn |
| Event trùng / Asynq redelivery | `dedupe_key` unique + claim `WHERE status...`; một row, một charge |
| Scorer definition đổi giữa lúc chạy | dùng snapshot work item; kết quả ghi `definition_snapshot_id`+`scorer_sha256` |
| Benchmark trial dispatch fail | trial `failed` + `error_code`; trial khác tiếp tục; report phản ánh |
| Trial `blocked` (budget/quota) | giữ `blocked`, chấm evidence; báo `correctness_passed` nếu có |
| Benchmark idempotency trùng khác params | 409 `idempotency_conflict` |
| Suite invalid (thiếu task, SHA sai…) | validate ở F15 apply → không apply; POST cũng 422 |
| Bảng F16/F17 chưa chạy (migration order) | 503 `eval_unavailable` (wiring thiếu), không panic |

## 8. Test plan
**Unit (`internal/factory/eval/...`)**
- Validate: fixture hợp lệ từ spec (scorer + suite + task) pass; negative: labels<2/trùng/không có label pass, target 0/2, stage không blueprint, extra top-level field, `scopeMode` sai giá trị, task thiếu/thừa, SHA không 40 hex, config trùng, model+harness, `x-aegis.branch` + override.
- Sampling deterministic; boundary 0/100; distribution ~rate trên 10k pseudo-id.
- Output validator; label mapping; `passed` tại biên `score == passingScore`.
- Report aggregator: pass_rate/avg_score/unknown; cost sum; zero trials.
- Retry classifier: 429 retryable, 401 non-retryable, invalid output retryable.
- Judge resolve precedence (4 nguồn) + unresolved warning.

**Integration (`tests/integration/...`, Go test + Asynq/NATS test harness)**
- `f18_scorer_pipeline_test.go`: run terminal → sampled scorer → `scorer_results` succeeded; retry 1 mock; exhausted → `unknown`; assert `run_state` + `work_item_events` không đổi.
- `f18_scorer_budget_test.go`: `scor:` budget set/charge; exhausted → no judge call; main `tsk_` spent unchanged; idempotent redelivery → 1 charge.
- `f18_benchmark_test.go`: 2 config × 2 task × 2 rep = 8 trials; max_parallel=2 → không quá 2 running; hoàn tất; report đúng; trial fail/blocked; cancel; repo pin SHA.
- `f18_routes_test.go`: 5 route + auth 401, cross-workspace 404, validate 400/422, idempotent replay 200, pagination.
- `f18_migration_test.go` (hoặc `tests/integration/migration_test.go` hiện có): 0019 áp dụng 1 transaction; `go test -race ./...`; `make lint`.

## 9. Acceptance criteria
- [ ] `0019_scorers_benchmarks.sql` up-only, 1 transaction; 4 bảng anchor + `benchmark_runs`; prefix đúng; không sửa migration cũ.
- [ ] Scorer/benchmark definition hợp lệ Open Factory Spec v0.2.0 chạy được; field lạ ngoài `x-` bị reject; definition không `x-aegis` chạy default.
- [ ] 6 default scorer template (optional) đúng target/10% sampling; không tự chèn vào git definition.
- [ ] Terminal run → đúng 1 current result; sampling deterministic; 0 tắt, 100 luôn; manual bỏ sampling.
- [ ] `classification/score/passed` đúng label+passingScore; `unknown` có 3 field NULL.
- [ ] Judge lỗi/timeout/route mất → `unknown`; run state bất biến; không exception ra consumer.
- [ ] Judge cost trừ vào task budget `scor:` (không phải `tsk_`), ceiling được tôn trọng; hết budget → unknown, không gọi judge.
- [ ] Retry ≤3, idempotency 1 row/1 charge; redelivery an toàn.
- [ ] Benchmark: suite/task/config/repetition → trials; trial là run thật qua `queue.Enqueue`; song song ≤ max_parallel; repo pin đúng 40-hex SHA; snapshot bất biến.
- [ ] Báo cáo cost + correctness + scorer + duration theo configuration/task; unknown không bị tính fail.
- [ ] 5 route §3.7 (+ optional) đúng request/response/error; R1 auth; workspace isolation 404; audit.
- [ ] Không thêm MCP tool; policy gate R13 tests vẫn xanh.
- [ ] Load-bearing rules mới có `Enforced by` trỏ test thật: R23 judge isolation, R24 `scor:` budget, R25 spec-validate.
- [ ] Deterministic rubric (`x-aegis.evaluator: {mode: deterministic, rules[]}`) chạy 0 token; `tasks/promote` redact secret và pin 40-hex SHA; Candidate Diff Mode trả đủ `delta` + `regressions[]` cho F20; Practice Clone (khi bật) luôn dọn DB tạm sau trial terminal.
- [ ] `go test -race ./...`, `make lint`, `gitnexus detect_changes()` sạch.

## 10. Task breakdown (ước lượng ~12–13 dev-day)
| # | Việc | Output | Est |
|---|---|---|---|
| 1 | Migration 0019 + store (Postgres/in-memory adapters) | `db/migrations/0019...`, `internal/factory/eval/store` | 1.0d |
| 2 | Validator/compiler scorer+suite+task; fixture; hook F15 | `internal/factory/eval/validate` | 1.5d |
| 3 | Sampling + RunContextResolver + terminal hook NATS + eval:tick + wire gatewayd | `eval/trigger`, `cmd/gateway/nats_consumer.go`, `cmd/gatewayd/main.go` | 1.5d |
| 4 | Judge route registry + client + prompt + output validator | `internal/factory/eval/judge` | 1.5d |
| 5 | `scorer:judge` Asynq worker: claim/retry/budget/audit | `internal/factory/eval/runner` | 1.5d |
| 6 | Benchmark compile/sync, launch, advance, budgets, cancel | `internal/factory/eval/bench` | 2.0d |
| 7 | Report aggregation | `eval/report` | 0.5d |
| 8 | HTTP routes 5 + optional; auth/errors | `internal/router/factory_eval_routes.go` | 1.0d |
| 9 | Tests integration + load-bearing rules + docs | `tests/...`, rules | 1.5d |
| 10 | *(Bổ sung)* Deterministic evaluator, `tasks/promote` (golden dataset), Candidate Diff Mode (`delta`/`regressions[]`), Ephemeral DB Practice Clone | `eval/deterministic`, `eval/bench`, `factory_eval_routes.go` | 1.5d |

## 11. Rủi ro & câu hỏi mở
**Rủi ro**
- **Judge bias / không nhất quán:** LLM-as-a-judge có thể thiên vị (vị trí, độ dài, model tự ưu tiên model mình). Giảm: 1 câu hỏi/label rõ, rubric cố định, lưu `judge_model/route`, threshold + sample, đối chiếu benchmark; chấp nhận classification không phải điểm chính xác tuyệt đối. Rubric/decision phải review như code.
- **Chi phí judge:** sample mặc định 100 theo spec (template default 6 dùng 10%); `samplingRate: 0` tắt; budget `scor:` cứng; transcript cap; không retry vô hạn. Cảnh báo benchmark tốn tiền (nhiều trial × scorer).
- **Prompt injection:** transcript là dữ liệu không tin cậy; đặt trong delimiter + system instruction "chỉ chấm, không thực thi"; output chỉ nhận label; judge không tool.
- **Rò rỉ secret qua judge prompt:** transcript phải scrub (`secret_scrub.mjs`) trước khi gửi provider ngoài; `x-aegis.judge.provider` nội bộ nếu ZDR yêu cầu.
- **Sai chi phí:** thiếu usage → `cost_tenths` ước lượng + cờ; ghi rõ nguồn.
- **Benchmark variance:** repetitions nhỏ → kết luận yếu; báo `unknown/failed`, không impute; so sánh có điều kiện (cùng task/SHA).
- **Throughput:** tick quét bảng lớn → cần index (`stage_runs` state/updated_at, `scorer_results` filter); batch + ctx timeout.

**Câu hỏi mở cần lead chốt**
1. Gateway judge route cụ thể (Anthropic/OpenAI/DeepSeek/OpenRouter) và credential env? Đề xuất `AEGIS_EVAL_JUDGE_ROUTES` + `AEGIS_EVAL_JUDGE_DEFAULT_ROUTE`; mặc định provider nào?
2. `benchmark_runs` (B1) và 2 route optional (B4) có được duyệt không? Anchor chưa liệt kê.
3. Transcript cho judge: F16 có `stage_runs.output_text` (64 KiB tail) + `output_json`; F18 đề xuất dùng 2 field này + run event ring (mất khi restart). Có cần bảng transcript đầy đủ (token cap 60k) không, hay chấp nhận output_text + output_json?
4. (Chốt với F16) `source='benchmark'` được thêm allowlist; worker-target = stage đầu tiên có worker đó (F16 không thêm `start_worker` v1). Cần lead xác nhận mapping worker→stage này thay vì entry worker trực tiếp.
5. Default budget: `AEGIS_SCORER_BUDGET_USD=0.50`/work item (thiếu config → `W0305`) và `budget_usd` bắt buộc khi launch benchmark — OK? Có cần approval cho benchmark vượt ngưỡng tiền không (F18 hiện không đi qua approval broker)?
6. Sampling default của generated 6 scorer: 10% (Warp) hay 100 (spec default)? Đề xuất field default 100 như spec; template dùng 10%.
7. `capability` scope mới cho evaluation? Hiện dùng auth workspace + capability token hiện có; chưa thấy scope riêng cho eval ở F15–F17.
8. Có chấp nhận judge là gateway LLM call (không chạy trong runner/sandbox) cho v1 không? `runner`/`secrets`/`mcpServers` của scorer được validate nhưng không thực thi.

## 12. Tham chiếu code
| Thành phần | Vị trí | Dùng gì |
|---|---|---|
| Dispatch run | `internal/queue/scheduler.go:33` (`DispatchTask`), `:116` (`Enqueue`, `asynq.TaskID(RunID)`, `MaxRetry(3)`) | Trial/run dispatch; judge dùng pattern Asynq riêng, **không** dùng `DispatchTask`. |
| Tick pattern | `internal/automation/automation.go:171` (`Tick`), `internal/automation/fire.go`, `cmd/gatewayd/main.go:394-407` | `eval:tick` mỗi phút + wiring gatewayd. |
| Route group | `internal/router/http_router.go:96`, `internal/router/automation_routes.go:34-35` | `/api/v1` group + auth + audit; workspace 404 pattern (`http_router.go:383-388`). |
| Budget | `internal/budget/task_budget.go` (`TaskBudget.SetLimit/TryCharge`), `internal/budget/run_accounting.go:31` (`TenthsFromUSD`), `internal/budget/runtime.go`, `internal/budget/postgres.go` | `scor:` budget; `db/migrations/0012_task_budget.sql`, `0013_budget_runtime.sql`. |
| Run terminal | `internal/cluster/run_state.go:68-86` (`Terminal`), `cmd/gateway/nats_consumer.go:94-129`; F16 `StageTerminalHook` (§7.6/§10) | Hook `eval.OnRunTerminal`; `run_state` migration 0014/0015. |
| Audit | `internal/audit/ledger.go` (`Event`, `Ledger.Append`) | `scorer.evaluated`, `benchmark.run.*`. |
| Approval / capability | `internal/approval/*`, `internal/capability/*`, `internal/router/policy_gate.go` | F18 không mở gate; không đổi; chỉ giữ auth/R13. |
| Idempotency | `internal/idempotency/store.go` (`Reserve`) | `benchmark_runs` idempotency + `scorer_results.dedupe_key`. |
| Transcript / secret | `node-daemon/event_buffer.mjs`, `node-daemon/secret_scrub.mjs`, `internal/stream/sse.go` (ring 2000), `node-daemon/executors/sdlc.mjs`, `engine_matrix.mjs`, `daemon.mjs` | Nguồn transcript + scrub; map harness→engine; stage/worker semantics. |
| Migrations | `db/migrations/0012_task_budget.sql`, `0015_automations.sql`, `db/migrations/run.sh` (R7) | Convention; 0019 mới. |
| Tests | `tests/integration/migration_test.go`, `tests/integration/load_bearing_rules_test.mjs`, `tests/authz/*` | Bổ sung test F18 + rule. |
