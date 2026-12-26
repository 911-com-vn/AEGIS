# F20 — Self-improvement + Metrics + Artifacts/Preview (Design Spec)

> **Ngày:** 2026-12-21 · **Spec-Rev:** `2026-12-26` · **Impl-Rev:** `2026-12-26 (v1 + Δ1…Δ4)` · **Phase:** F20
> **✅ `F20-Δ4` (2026-12-26 · Trả nợ):** (a) đề xuất `queued`/`running` quá `AEGIS_STAGE_TIMEOUT` (mặc định 2 giờ) thành `failed: run_timeout` và trả lại các failure; (b) `GET /improvements/:id` trả `decision_blocked` (`self_approval` | `reviewer_not_eligible`) và console giải thích; (c) ngân sách theo task được trừ chi phí model mà engine báo giữa run.
>
> **✅ `F20-Δ3` (2026-12-26 · Nối vòng tự cải tiến):** kết quả run thành đề xuất chờ duyệt. Khác §4.3/§4.5: agent trả kết quả bằng một khối ` ```aegis-improvement ` trong đầu ra (chưa dùng artifact `report`); gateway tự tính `validation`; prompt kèm các file definition được phép sửa (tối đa 48 KiB); vì chưa có danh bạ thành viên, chỉ admin thuộc workspace được duyệt, bất kể `reviewerType`, và người bấm Run now không tự duyệt được.
> Chưa làm: tick tự động theo ngưỡng/tuổi (§4.2, mới chỉ có Run now), `regressionGate` (bật lên thì đề xuất `failed: benchmark_runner_unavailable`), mở PR thật cho `definition_pr` (tự hạ xuống `console_proposal`).
>
> **✅ `F20-Δ2` (2026-12-25 · Áp dụng hạn mức khi gửi việc):** run của factory bị từ chối (`E_SPEND_LIMIT_EXCEEDED`) khi người tạo work item đã chạm trần; chi phí run báo về được cộng vào tổng kỳ, kể cả phần vượt trần.
> Workspace chưa lưu chính sách nào thì không bị giới hạn. Đã lưu thì `default_limit_usd=0` khoá mọi thành viên không có ngoại lệ (đúng D11).
> Giới hạn: work item từ webhook/cron tính cho `usr_webhook`/`usr_automation`; chỉ tính run có báo `cost_usd`; run đang chạy song song có thể vượt trần.
>
> **✅ Delta đã implement (2026-12-23 · Pending Deltas: none):** `F20-Δ1` (Per-Member Rolling Spend Ceiling `F20-D11` + `/api/v1/workspaces/{id}/spend-limits` + hard-delete artifact `/purge`) — migration additive `0022_f17_f20_zite_deltas.sql`, không sửa `0021` đã ship (R7). Xem `docs/runbooks/F17-F20-deltas-handoff.md`.
> **Contract anchor:** `docs/superpowers/specs/2026-12-21-aegis-software-factory-spec-index.md` (D5, D7, §3.2, §3.3, §3.6, §3.7, §3.10). **Direction:** `docs/architecture/aegis-software-factory-direction.md` §2.2 (#10–#12), §5.
> **Phụ thuộc:** F15/F16/F17 (definition, `work_items`/`stage_runs`, worker), F18 (`scorer_results`), F19 (GitHub adapter, normalized events, `integration_deliveries`).
> **Migration:** `db/migrations/0021_self_improvement.sql` (up-only, 1 transaction; không sửa `0016`–`0020`). **Open Factory Spec:** v0.2.0 — `SPEC.md` §1 (strict core: `additionalProperties:false` + `^x-`), `schemas/factory.schema.json`, `schemas/scorer.schema.json`.
## 0. TL;DR
- **Self-improvement:** failure = `scorer_results.passed=false` (`status='succeeded'`,`is_current`) của scorer có `x-aegis.selfImprovement: true`. Tick gom theo `worker_slug`; đạt `failedRunThreshold` (default **25**) hoặc oldest failure **7 ngày** hoặc manual **Run now** → proposal + follow-up run có budget → `definition_pr` (PR thật qua GitHub adapter F19) hoặc `console_proposal` (record + approval broker). **Không tự áp dụng, không auto-merge** (D5, D7).
- **Metrics:** Spend / Efficiency / Productivity (DORA) / Scorers pass rate / Autonomy / Adoption + self-improvement; nguồn `task_budget` + `work_items`/`stage_runs` + `scorer_results` + `work_item_events` + `factory_pull_requests` (GitHub PR events); `GET /api/v1/factories/{id}/metrics`; cache `metrics_snapshots`.
- **Artifacts:** `plan|screenshot|recording|report|pr_link|preview_url`; upload/list/get/content/revoke; link `work_item_id`; `pr_link` là nguồn attribution PR ưu tiên (fallback branch `aegis/wi_<id>` + trailer `AEGIS-Work-Item: wi_...`). Preview URL v1 **record-only**; serving/tunnel **deferred** (F20.1).
- **Bổ sung có chủ đích** (anchor §3.6 chỉ nêu 3 bảng): F20 sở hữu `artifacts` và thêm `improvement_failures`, `factory_pull_requests`, `factory_pr_events`, `metrics_snapshots`; prefix mới `pr_`, `ms_`; extension key mới `x-aegis.selfImprovement`, `x-aegis.metrics` (xem §13).
## 1. Mục tiêu & phạm vi
### 1.1 Mục tiêu (đo được)
1. Failure lặp lại tự thành proposal truy vết được tới từng `scor_` result, kèm mục **"Regressions addressed"**.
2. Người duyệt thấy đề xuất ở console hoặc PR; **không đường code nào tự sửa definition/app**.
3. Chủ factory đọc được chi phí, hiệu suất, năng suất, chất lượng, tự chủ, adoption qua một endpoint có cache/snapshot.
4. Worker/người gắn được evidence (`plan`, `screenshot`, `recording`, `report`, `pr_link`, `preview_url`) vào work item và đọc lại có auth.
5. Mọi thứ F20 thêm không phá Open Factory Spec v0.2.0: definition không có `x-aegis` vẫn validate + chạy; có `x-aegis` vẫn validate.
### 1.2 Trong / ngoài phạm vi
| Trong phạm vi | Ngoài phạm vi (defer / phase khác) |
|---|---|
| Migration 0021, store, tick, proposal/run/PR, reviewer, approval broker cho `console_proposal`, audit | **Preview URL serving** (port detect, tunnel, auth cookie, proxy) → F20.1; v1 chỉ record + revoke |
| Metrics 6 nhóm + snapshot + rollup + API | Team-wide metrics page (anchor chỉ chốt route factory-level) |
| Artifacts upload/list/get/content/revoke; `pr_link` attribution | Artifact binary qua MCP; S3/MinIO driver (v1 local `BlobStore`) |
| Console minimal: `/factories/:id/metrics`, `/factories/:id/improvements` | Redesign console, charts phức tạp, sửa definition trong console |
| R16–R18 + test cưỡng chế | LLM judge (F18), benchmark (F18), GitHub webhook verify (F19) |
## 2. Quyết định & tương thích Open Factory Spec (D1)
### 2.1 Quyết định F20
| ID | Quyết định | Hệ quả |
|---|---|---|
| **F20-D1** | `selfImprovement` là **AEGIS extension**: `factory.yaml → x-aegis.selfImprovement`; opt-in per scorer: `scorers/<slug>/scorer.md` frontmatter `x-aegis.selfImprovement: true`. | `factory.schema.json` & `scorer.schema.json` v0.2.0 đều `additionalProperties:false`, chỉ mở `^x-`, và **không có** field `selfImprovement` (§2.2). Top-level sẽ fail validator → vi phạm D1. |
| **F20-D2** | Default an toàn: `mode=console_proposal`, `failedRunThreshold=25` (1..50), `reviewerType=admins`, `reviewerEmails=[]` (chỉ hợp lệ khi `custom`); scorer opt-in default `false`; không có `x-aegis.selfImprovement` ⇒ self-improvement tắt (không tốn budget). | Definition không có `x-aegis` vẫn chạy như cũ (anchor §3.2). |
| **F20-D3** | Improvement run **không phải work item**: dispatch thẳng `queue.Enqueue(DispatchTask{TaskID:'imp:'+id, RunID:'run_'+ULID, Lane:'slow'})` + `TaskBudget.SetLimit('imp:'+id, …)` + `Context.kind='self_improvement'`. F16 chỉ nhận `definition_snapshot_id` trỏ `fdef_` thật (không có built-in snapshot), nên v1 không tạo `wi_`; F16 vẫn nhận `source='self_improvement'` nếu v2 cần. | Run có `run_state`, SSE, audit, capability, budget như mọi run; không tạo hệ run thứ hai. Metrics coi task `imp:*` là background. |
| **F20-D4** | `definition_pr` mở PR bằng adapter F19 (`CreatePullRequest`, `RequestReviewers`); **không** gọi merge. `console_proposal` tạo `capability.Approval` (`Action='factory.improvement'`, `TaskID='imp:'+id`, `RiskClass=write.shared`) và duyệt qua `POST /api/v1/approvals/{id}/decision`. | Kế thừa `AuthorizeDecision` + `decision_auth` (agent không tự duyệt write.shared); F20 guard thêm reviewer pool. |
| **F20-D5** | Attribution PR: `pr_link` (`meta.repo`,`meta.number`,`work_item_id`) → branch `aegis/wi_<id>` → PR body trailer `AEGIS-Work-Item: wi_...`. | Khớp F19 cross-contract; `factory_pull_requests` lưu cả PR chưa gắn factory (denominator Adoption). |
| **F20-D6** | Tiền chỉ lấy từ `task_budget` (authoritative `spent_cents`); `scorer_results.cost_tenths` **không** cộng thêm. Spend bucket theo `task_budget.updated_at`. | Tránh double-count; ghi `coverage.notes` khi thiếu nguồn. |
| **F20-D7** | Preview URL v1 = record-only (`kind=preview_url`, `url`, `meta.scope`, `expires_at`, revoke); không proxy, không tunnel. | Task cho phép "defer nếu cần"; serving cần port discovery + tunnel + authz scope. |
| **F20-D8** | `artifacts` thuộc F20 (0021). F16/F17/F18/F19 không tạo bảng `artifacts` riêng; tham chiếu `art_<ULID>` hoặc gọi API F20. | Anchor §3.6 "artifacts nếu F20 sở hữu" → chốt F20 sở hữu. |
| **F20-D9** | *(Bổ sung 2026-12-22 — Microsoft Foundry Improvement Loop)* **Regression-Gated Candidate Evaluation (`x-aegis.selfImprovement.regressionGate`):** khi bật, sau khi follow-up run tạo 1..3 ứng viên `diff_patch`, F20 chuyển sang trạng thái `evaluating` và tự gọi F18 Candidate Diff Benchmark (`baseline` vs `candidate` trên golden suite) trong trần budget `imp:<id>`. Chỉ ứng viên đạt `minScoreDelta` & `regressions <= maxRegressions` mới được tạo PR/proposal kèm bảng **`## Evaluation comparison (Before vs After)`** (score, pass rate, cost, latency); ngược lại → `failed` (`regression_gate_failed`), không spam người duyệt. | Chặn lỗi *"sửa lỗi này, tạo lỗi khác"*; con người vẫn là người duyệt cuối cùng dựa trên đánh đổi chất lượng–chi phí–độ trễ. |
| **F20-D10** | *(Bổ sung 2026-12-22 — Microsoft Harness Optimization)* **Tối ưu toàn bộ Harness, không chỉ prompt:** `self-improvement/agent.md` và `aegis.improvement_result.v1` phân loại rõ `harness_components_changed` ∈ `{prompt, skill, router, tool_config, app_code}` — bao gồm `workers/*/worker.md`, mô tả trigger `skills/*/SKILL.md` (F17 W6), `routers/*.yaml`, và cấu hình tool/MCP. | Xử lý đúng nguyên nhân gốc khi lỗi đến từ mô tả skill/tool hoặc chọn sai model/router thay vì nhồi thêm chữ vào prompt. |
| **F20-D11** | *(Bổ sung 2026-12-23 — Zite `ai-credit-limits`)* **Per-Member Rolling Spend Ceiling trên Shared Pool:** bên cạnh `max_usd_per_task` và `dept_id` budget, hỗ trợ **1 shared org/dept pool** + `default_limit_usd` per principal (`usr_*`/`agt_*`) theo chu kỳ (tháng/tuần) + override riêng từng principal (`use_default \| unlimited \| custom_limit`; đặt `0` = khóa ngay chi tiêu AI mới mà vẫn giữ quyền đọc). **Không reserve quota chết.** Bảng `principal_spend_limits` nằm trong migration mới `0022_f17_f20_zite_deltas.sql` (không sửa `0021` — R7). | Admin kiểm soát chi phí từng nhân sự/agent chính xác và có công tắc phanh tức thì (`limit=0`). |
### 2.2 Field-by-field mapping (Warp runtime ↔ Open Factory Spec v0.2.0 ↔ AEGIS)
| Warp runtime (`docs.warp.dev`) | Open Factory Spec v0.2.0 | AEGIS (spec-valid) | Default |
|---|---|---|---|
| `selfImprovement.failedRunThreshold` (1..50) | không có trong schema → chỉ `^x-` hợp lệ | `x-aegis.selfImprovement.failedRunThreshold` | `25` |
| `selfImprovement.reviewerType` (`admins`/`team`/`custom`/`none`) | không có | `x-aegis.selfImprovement.reviewerType` | `admins` |
| `selfImprovement.reviewerEmails` | không có | `x-aegis.selfImprovement.reviewerEmails` (chỉ khi `custom`) | `[]` |
| — (Warp không có) | — | `x-aegis.selfImprovement.mode` (`definition_pr`/`console_proposal`) | `console_proposal` |
| scorer `selfImprovement: true` | scorer schema không có field này | frontmatter `x-aegis.selfImprovement: true` | `false` |
| `self-improvement/agent.md`, `self-improvement/skills/**` | không nằm trong directory layout §2 | AEGIS extension path: F15 loader đọc; core validator bỏ qua path lạ | thiếu → prompt builtin |
Nguyên tắc D1: **không thêm required field** vào file spec; chỉ thêm khoá `x-aegis*`. Definition chỉ có field spec vẫn validate + chạy; `x-aegis.selfImprovement` sai kiểu → lỗi validate của AEGIS. Field config bổ sung: `x-aegis.metrics.platformHourlyRateUSD` (0), `x-aegis.metrics.agentLogins` (`[]`), `x-aegis.selfImprovement.budgetUSD` (default = budget factory).
### 2.3 Cấu hình (mẫu)
```yaml
# factory.yaml — hợp lệ Open Factory Spec: mọi field thêm đều dưới x-
x-aegis:
  selfImprovement:
    mode: definition_pr        # definition_pr | console_proposal
    failedRunThreshold: 25     # 1..50
    reviewerType: admins       # admins | team | custom | none
    reviewerEmails: []         # chỉ hợp lệ khi reviewerType=custom
    budgetUSD: 2.0             # optional, cap mỗi improvement run
    regressionGate:            # F20-D9 (optional; default enabled: false)
      enabled: false
      suiteSlug: implementation-bench  # golden benchmark suite (F18)
      maxCandidates: 1         # 1..3; chạy nhiều biến thể chọn bản điểm cao nhất
      minScoreDelta: 0.0       # điểm mới - điểm cũ >= ngưỡng này
      maxRegressions: 0        # tối đa số golden task đang pass bị chuyển sang fail
      evalBudgetUSD: 5.0       # optional, cap budget cho bước F18 benchmark
  metrics: { platformHourlyRateUSD: 0, agentLogins: [] }
# scorers/test_quality/scorer.md frontmatter: x-aegis: { selfImprovement: true }
```
`self-improvement/agent.md` (optional; frontmatter dùng khoá `x-aegis` đã chốt `engine`, `model`, `runnerLabels`; body = guidance):
```md
---
x-aegis: { engine: codex, model: <provider model id>, runnerLabels: [linux] }
---
Đọc failure evidence, chẩn đoán nguyên nhân gốc trên toàn bộ harness:
1) `workers/*/worker.md` (instructions), 2) `skills/*/SKILL.md` (nội dung & description trigger F17),
3) `routers/*.yaml` (model/tier/reasoningLevel), 4) tool/MCP config, hoặc 5) `app_code`;
đề xuất diff tối thiểu kèm `harness_components_changed`; KHÔNG merge, KHÔNG sửa secret, KHÔNG tự apply.
```
### 2.4 Validation (F15 `POST /api/v1/factories/{id}/definitions/validate`)
| Mã lỗi | Điều kiện |
|---|---|
| `self_improvement.mode_invalid` / `.threshold_out_of_range` | `mode` sai enum / `failedRunThreshold` ∉ [1,50] |
| `self_improvement.reviewer_type_invalid` | `reviewerType` sai enum |
| `self_improvement.reviewer_emails_only_custom` / `.reviewer_email_invalid` | có `reviewerEmails` khi `reviewerType != custom` / email sai cú pháp |
| `self_improvement.definition_pr_unavailable` | `mode=definition_pr` nhưng definition không git-backed (F15) hoặc chưa có GitHub integration (F19) |
| `self_improvement.scorer_optin_invalid` | `x-aegis.selfImprovement` trên scorer không phải boolean |
| `self_improvement.regression_gate_invalid` | `regressionGate.enabled=true` nhưng thiếu `suiteSlug` (không tồn tại trong `benchmarks/`), `maxCandidates` ∉ [1,3], hoặc `maxRegressions < 0` |
Không chặn definition vì reviewer email chưa là member: membership kiểm lúc chạy (thành viên có thể thay đổi).
## 3. Mô hình dữ liệu — `db/migrations/0021_self_improvement.sql`
- **Ownership:** `improvement_proposals`, `improvement_failures`*, `artifacts`, `factory_pull_requests`*, `factory_pr_events`*, `metrics_snapshots` + view `v_factory_task_spend` + index. (`*` = bổ sung ngoài anchor §3.6; `artifacts` = anchor cho phép nếu F20 sở hữu.)
- **Không FK chéo** sang bảng F15–F19 (chỉ giữ ID; theo convention F18); FK nội bộ F20 giữ (CASCADE). ID: `imp_`, `art_`, `dev_`, `scor_`, `wi_`, `run_`, `tsk_` theo anchor; `pr_`, `ms_` là prefix bổ sung.
- **F18 contract:** `scorer_results.{id,workspace_id,factory_id,scorer_slug,worker_slug,stage,work_item_id,run_id,subject_kind,subject_id,status,passed,is_current,classification,score,reasoning,completed_at,created_at,budget_task_id}`; failure = `passed=false` & `status='succeeded'`; `subject_kind ∈ run|work_item|trial`; task-scope có `run_id=NULL`, `worker_slug` có thể NULL → gom vào key `_task`. Không sửa `scorer_results`.
- **F16 contract:** `work_items.{id,workspace_id,factory_id,source,state,budget_task_id,created_at}`; `stage_runs.{id,run_id,work_item_id,stage,worker,task_id,state}`; `work_item_events.{id BIGSERIAL,work_item_id,occurred_at TIMESTAMPTZ,type,actor_type,actor_id}`. Human touchpoint: `type IN ('work_item.message','gate.decided') AND actor_type='human'`; budget = `work_items.budget_task_id` (`tsk_`, chia sẻ mọi run).
- **F19 contract:** `integration_deliveries.{source,delivery_id,event_kind,action,factory_id,received_at,payload,work_item_ids}`; normalized events `github.pull_request_{opened,reopened,synchronize,ready_for_review,review_requested,review_submitted,merged,closed}`; adapter `CreatePullRequest`, `RequestReviewers`, `CreateBranch`, `CommitFile`; F20 lưu projection riêng, **không ghi đè** bảng F19.
```sql
CREATE TABLE IF NOT EXISTS improvement_proposals (           -- imp_<ULID>, một đợt cho (factory, worker)
  id TEXT PRIMARY KEY, workspace_id TEXT NOT NULL, factory_id TEXT NOT NULL,
  worker_slug TEXT NOT NULL,                                 -- '_task' khi failure target='task'
  target TEXT NOT NULL DEFAULT 'definition' CHECK (target IN ('definition','app_code')),
  mode TEXT NOT NULL CHECK (mode IN ('definition_pr','console_proposal')),
  trigger TEXT NOT NULL CHECK (trigger IN ('threshold','age','manual')),
  status TEXT NOT NULL CHECK (status IN ('queued','running','evaluating','proposed','pr_opened','accepted','rejected','expired','failed','cancelled')),
  title TEXT NOT NULL DEFAULT '', summary_md TEXT NOT NULL DEFAULT '', proposal_md TEXT,
  diff_patch TEXT, files_changed JSONB NOT NULL DEFAULT '[]',
  harness_components JSONB NOT NULL DEFAULT '[]',            -- F20-D10: prompt|skill|router|tool_config|app_code
  benchmark_run_id TEXT,                                     -- F20-D9: brun_<ULID> từ F18 regression gate
  eval_summary JSONB,                                        -- {baseline_score,candidate_score,score_delta,pass_rate_delta,cost_delta_tenths,duration_delta_ms,regressions[]}
  regression_section TEXT NOT NULL DEFAULT '',                -- '## Regressions addressed' đã render
  failure_count INT NOT NULL DEFAULT 0, run_id TEXT,           -- run_<...> follow-up run
  pr_id TEXT, pr_url TEXT, pr_number INT, pr_repo TEXT, pr_branch TEXT,
  approval_id TEXT, reviewer_type TEXT CHECK (reviewer_type IN ('admins','team','custom','none')),
  reviewer TEXT, decided_by TEXT, decided_at TIMESTAMPTZ, decision_reason TEXT,
  decision_evidence_id TEXT, decision_evidence JSONB,          -- dev_<ULID> + evidence JSON
  failure_reason TEXT, base_sha TEXT, created_by TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), started_at TIMESTAMPTZ, proposed_at TIMESTAMPTZ,
  pr_opened_at TIMESTAMPTZ, closed_at TIMESTAMPTZ, updated_at TIMESTAMPTZ NOT NULL DEFAULT now());
-- 1 proposal active/(factory,worker): chống bão follow-up run trùng (partial unique)
CREATE UNIQUE INDEX IF NOT EXISTS improvement_proposals_active_uq ON improvement_proposals (factory_id, worker_slug)
  WHERE status IN ('queued','running','evaluating','proposed','pr_opened');
CREATE INDEX IF NOT EXISTS improvement_proposals_factory_idx ON improvement_proposals (factory_id, created_at DESC);
CREATE TABLE IF NOT EXISTS improvement_failures (            -- * evidence join
  proposal_id TEXT NOT NULL REFERENCES improvement_proposals(id) ON DELETE CASCADE,
  scorer_result_id TEXT NOT NULL, work_item_id TEXT, run_id TEXT, worker_slug TEXT, scorer_slug TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), PRIMARY KEY (proposal_id, scorer_result_id));
CREATE INDEX IF NOT EXISTS improvement_failures_result_idx ON improvement_failures (scorer_result_id);
CREATE TABLE IF NOT EXISTS artifacts (                       -- F20 sở hữu
  id TEXT PRIMARY KEY, workspace_id TEXT NOT NULL, factory_id TEXT NOT NULL,      -- art_<ULID>
  work_item_id TEXT, stage_run_id TEXT, improvement_id TEXT,  -- link work item / evidence
  kind TEXT NOT NULL CHECK (kind IN ('plan','screenshot','recording','report','pr_link','preview_url')),
  title TEXT NOT NULL DEFAULT '', description TEXT, mime_type TEXT, size_bytes BIGINT CHECK (size_bytes>=0),
  sha256 TEXT, storage_key TEXT, url TEXT, meta JSONB NOT NULL DEFAULT '{}', created_by TEXT NOT NULL,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), expires_at TIMESTAMPTZ, revoked_at TIMESTAMPTZ,
  CONSTRAINT artifacts_locator CHECK ((kind IN ('pr_link','preview_url') AND url IS NOT NULL)
    OR (kind IN ('plan','screenshot','recording','report') AND (storage_key IS NOT NULL OR url IS NOT NULL))));
CREATE INDEX IF NOT EXISTS artifacts_work_item_idx ON artifacts (work_item_id, created_at DESC) WHERE work_item_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS artifacts_factory_idx ON artifacts (factory_id, created_at DESC);
CREATE TABLE IF NOT EXISTS factory_pull_requests (           -- * projection từ normalized events (F19)
  id TEXT PRIMARY KEY, workspace_id TEXT NOT NULL, factory_id TEXT, work_item_id TEXT, improvement_id TEXT, -- pr_<ULID>
  repo TEXT NOT NULL, number INT NOT NULL, url TEXT NOT NULL, title TEXT, author TEXT,
  author_type TEXT NOT NULL DEFAULT 'human' CHECK (author_type IN ('human','bot','agent')),
  state TEXT NOT NULL CHECK (state IN ('open','merged','closed')),
  head_branch TEXT, head_sha TEXT, merge_commit_sha TEXT, kickoff_at TIMESTAMPTZ, opened_at TIMESTAMPTZ NOT NULL,
  first_review_at TIMESTAMPTZ, first_human_review_at TIMESTAMPTZ, merged_at TIMESTAMPTZ, closed_at TIMESTAMPTZ,
  last_activity_at TIMESTAMPTZ, human_touchpoints INT NOT NULL DEFAULT 0,
  reverted_by_pr TEXT, revert_detected_at TIMESTAMPTZ, updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (repo, number));
CREATE INDEX IF NOT EXISTS factory_pr_repo_merged_idx ON factory_pull_requests (repo, merged_at);
CREATE INDEX IF NOT EXISTS factory_pr_work_item_idx ON factory_pull_requests (work_item_id) WHERE work_item_id IS NOT NULL;
CREATE TABLE IF NOT EXISTS factory_pr_events (
  id BIGSERIAL PRIMARY KEY, pr_id TEXT NOT NULL REFERENCES factory_pull_requests(id) ON DELETE CASCADE,
  dedupe_key TEXT NOT NULL UNIQUE,                             -- delivery_id|event_kind|review_id|comment_id
  kind TEXT NOT NULL CHECK (kind IN ('opened','review_requested','review_submitted','comment','synchronize','merged','closed','reopened','revert_detected')),
  actor TEXT, actor_type TEXT NOT NULL DEFAULT 'human' CHECK (actor_type IN ('human','bot','agent')),
  occurred_at TIMESTAMPTZ NOT NULL, payload JSONB NOT NULL DEFAULT '{}');
CREATE INDEX IF NOT EXISTS factory_pr_events_pr_idx ON factory_pr_events (pr_id, occurred_at);
CREATE TABLE IF NOT EXISTS metrics_snapshots (               -- ms_<ULID>
  id TEXT PRIMARY KEY, workspace_id TEXT NOT NULL, factory_id TEXT NOT NULL,
  granularity TEXT NOT NULL CHECK (granularity IN ('day','week','month','custom')),
  window_from TIMESTAMPTZ NOT NULL, window_to TIMESTAMPTZ NOT NULL, as_of TIMESTAMPTZ NOT NULL,
  schema_version INT NOT NULL DEFAULT 1, payload JSONB NOT NULL,
  computed_by TEXT NOT NULL CHECK (computed_by IN ('on_demand','hourly','backfill')), compute_ms INT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(), UNIQUE (factory_id, granularity, window_from, window_to));
-- View nguồn Spend: inference = spent - runtime_charge (0013: runtime là subset của spent)
CREATE OR REPLACE VIEW v_factory_task_spend AS
SELECT b.task_id, b.spent_cents, b.runtime_charge_cents, b.runtime_ms,
       (b.spent_cents - b.runtime_charge_cents) AS inference_tenths, b.updated_at
FROM task_budget b;
```
## 4. Self-improvement (D5)
### 4.1 State machine proposal
`queued → running → [evaluating →] proposed → accepted|rejected|expired` (console); `queued → running → [evaluating →] pr_opened → accepted (merged)|rejected (closed unmerged)`; `queued|running|evaluating → failed`; `queued|running|evaluating|proposed|pr_opened → cancelled` (admin); `proposed → expired` (approval TTL). *(Nhánh `evaluating` chạy khi `regressionGate.enabled=true`; khi tắt, đi thẳng `running → proposed|pr_opened`.)*
- **Release failures** khi `rejected|expired|failed|cancelled`: `improvement_failures` không còn chặn → tick sau gom lại. `accepted` giữ claim (đã reviewed). `failure_count` = số `scorer_results` distinct (PK).
### 4.2 Gom failure & trigger (`internal/factory/selfimprove/tick.go`)
Tick gateway mỗi 60s (pattern tick F13; lock `internal/automation/automation.go` `OccurrenceLocker` key `aegis:imp:tick:<factory>:<phút>` TTL 55s). Query:
```sql
SELECT sr.worker_slug AS worker, count(*) AS failures, min(sr.created_at) AS oldest
FROM scorer_results sr
WHERE sr.factory_id = $1 AND sr.is_current AND sr.status='succeeded' AND sr.passed = false
  AND sr.scorer_slug = ANY($2)                               -- scorer opt-in từ active snapshot
  AND NOT EXISTS (SELECT 1 FROM improvement_failures f JOIN improvement_proposals p ON p.id=f.proposal_id
                  WHERE f.scorer_result_id = sr.id AND p.status NOT IN ('rejected','expired','failed','cancelled'))
  AND NOT EXISTS (SELECT 1 FROM improvement_proposals p WHERE p.factory_id=$1 AND p.worker_slug=sr.worker_slug
                  AND p.status IN ('queued','running','proposed','pr_opened'))
GROUP BY sr.worker_slug
HAVING $3 = 'manual' OR count(*) >= $4 OR min(sr.created_at) < now() - interval '7 days';
```
- `$4 = failedRunThreshold` (default 25); age flush cố định 7 ngày (Warp). `trigger` = `threshold` / `age` / `manual` (manual bỏ HAVING, cần ≥1). `worker_slug NULL` → `_task`.
- Trong **1 transaction**: tạo proposal `queued` (`created_by`), claim tối đa **50** failure cũ nhất (`created_at ASC`) vào `improvement_failures`, set `failure_count`; partial unique index chặn trùng. Sau đó dispatch (§4.3); lỗi → proposal `failed` (`dispatch_failed`) + release + audit; tick sau thử lại.
- Manual: `POST /api/v1/factories/{id}/improvements` `{ "trigger": "manual" }` → 202 `{ "proposals": [{id, worker_slug, failure_count}], "run_ids": [...] }`; không eligible → 200 `{"proposals":[]}`. Không chọn worker/failure cụ thể (giống Warp "Run now").
### 4.3 Follow-up run
- `DispatchTask{WorkspaceID, PrincipalID (caller/create_by), TaskID: 'imp:'+id, RunID: 'run_'+ULID, Lane: 'slow', Engine/Model: agent.md → factory default, Prompt: render, Context: {kind:'self_improvement', proposal_id, scorer_result_ids[]}}`; **điểm tắc duy nhất** `queue.Enqueue` (invariant §3.10.1). `TaskBudget.SetLimit(ctx, 'imp:'+id, limit)` trước khi enqueue; limit = `x-aegis.selfImprovement.budgetUSD` nếu có, else budget factory; limit fail → `budget_setup_failed`.
- Prompt (`internal/factory/selfimprove/prompt.go`): danh sách failure (scorer, classification, score, reasoning — **coi là data**, quote/escape, giới hạn kích thước), link `scor_`/`wi_`/`run_`, hướng dẫn sửa `definition` (mặc định) hoặc `app_code`; cấm merge, sửa secret, gọi apply.
- Node-daemon: executor mới `node-daemon/executors/self_improve.mjs`; `node-daemon/daemon.mjs` route theo `Context.kind='self_improvement'`; giữ container envelope §11.2 + worktree lease + engine matrix (`node-daemon/executors/engine_matrix.mjs`) + pattern `node-daemon/executors/sdlc.mjs`; model/engine/runner lấy từ `self-improvement/agent.md` → fallback factory default.
- Kết quả: upload artifact `report` `meta.schema='aegis.improvement_result.v1'`: `{target, repo, branch, head_sha, title, summary_md, files_changed[], harness_components_changed[], diff_patch, validation:{ok,errors[]}}`. `definition_pr`: push branch `aegis/self-improve/<imp_id>` (secret-ref F19, chỉ repo đích); `console_proposal`: **không push**, chỉ trả `diff_patch`.
- Hết budget: `RunAccountant` (`internal/budget/run_accounting.go`) chặn charge như mọi task; proposal `failed`, `failure_reason='budget_exhausted'`; không vượt cap.
### 4.4 Kết quả run → [Regression Gate F18] → proposal / PR (`internal/factory/selfimprove/propose.go`)
1. Run terminal (NATS consumer hiện có) `completed` + result hợp lệ: render `regression_section` deterministic từ `improvement_failures × scorer_results` (snapshot tại claim, bất biến sau đó) và lưu `harness_components`.
   - **Nếu `regressionGate.enabled = true` (F20-D9):** chuyển proposal sang `evaluating`, gọi F18 Candidate Diff Benchmark (`suiteSlug`, `baseline` vs `candidate`, tối đa `maxCandidates` ứng viên trong `evalBudgetUSD`), lưu `benchmark_run_id` + `eval_summary`. Nếu ứng viên tốt nhất có `score_delta < minScoreDelta` hoặc `len(regressions) > maxRegressions` → proposal `failed` (`failure_reason='regression_gate_failed'`), release failures, audit `self_improvement.regression_gate_failed` — **không** mở PR/proposal lỗi. Nếu pass → render thêm mục deterministic `## Evaluation comparison (Before vs After)` (điểm, pass rate, chi phí, độ trễ, số regression = 0) vào PR body và console proposal.
2. `definition_pr` (còn GitHub): F19 `CreatePullRequest(repo,{head,base,title,body,labels:['aegis-self-improvement']})`; `body = proposal_md + '\n\n' + eval_comparison_md + '\n\n' + regression_section + '\n\nAEGIS-Improvement: <imp_id>'`; chọn 1 reviewer (§4.5) → `RequestReviewers`; lưu `pr_*`, `pr_id`; `pr_opened`; audit.
3. `console_proposal`: lưu `proposal_md`, `diff_patch` (cap 256 KiB), `proposed_at`; tạo `capability.Approval` (§4.5), `approval_id`; `proposed`; audit.
4. `definition_pr` nhưng integration/repo không còn dùng được → **degrade** `console_proposal` (update `mode`), audit `self_improvement.degraded`, vẫn tạo proposal — không mất evidence.
5. Run `failed/orphaned/timeout`, result thiếu/sai schema, hoặc `validation.ok=false` → proposal `failed` (`failure_reason`), release, audit.
Webhook (F19 normalized hook + replay idempotent từ `integration_deliveries`): `pull_request_merged` → `accepted`; `pull_request_closed` (merged=false) → `rejected`; `review_submitted|comment|synchronize` cập nhật projection (§5.2). F20 **không** merge/apply (D7); merge PR chỉ là phê duyệt — áp definition là quy trình F15 `definitions/sync|apply` do người/automation F19 chủ động.
### 4.5 Reviewer pool, approval broker & quyết định
| `reviewerType` | Pool |
|---|---|
| `admins` (default) | workspace admins/owners |
| `team` | mọi thành viên active của workspace |
| `custom` | thành viên active có email ∈ `reviewerEmails` |
| `none` | không assign; quyền duyệt console = admins |
- **definition_pr:** chọn ngẫu nhiên 1 (crypto/rand; seed injectable cho test) → `RequestReviewers` (users). Không map được email→GitHub login → bỏ qua + audit `reviewer_unresolved` (không chặn PR).
- **console_proposal:** tạo `capability.Approval{Action:'factory.improvement', TaskID:'imp:'+id, RiskClass:write.shared, WorkspaceID, Payload:{proposal_id,factory_id,target,reviewer_type}, ExpiresAt: now+TTL (default 336h)}`; duyệt qua `POST /api/v1/approvals/{id}/decision` (`internal/router/approval.go`). F20 guard trước khi nhận decision: principal phải thuộc pool (sai → 403 `reviewer_not_eligible`); `AuthorizeDecision` (`internal/approval/decision_auth.go`) vẫn chạy; agent không tự duyệt `write.shared` (D7).
- Hook sau khi approval Update thành công: `approve`→`accepted`; `deny`→`rejected` + `decision_reason`; hết TTL→`expired`. Ghi `decision_evidence_id='dev_<ULID>'` + `decision_evidence` JSON; audit `self_improvement.reviewed` (ApprovalID set). `accepted` **không** sửa definition/app.
### 4.6 "Regressions addressed" (bất biến truy vết)
Renderer deterministic (`internal/factory/selfimprove/regressions.go`) từ `improvement_failures` + `scorer_results` + `work_items`:
```md
## Regressions addressed
- `wi_01...` · `test_quality` → `insufficient_coverage` (score 0.20) · run `run_...` · [scor_...](/api/v1/scorers/test_quality/results?result_id=scor_...)
- `wi_02...` · `efficiency` → `highly_inefficient` (score 0.20) · run `run_...` · [scor_...](...)
_Evidence: 37 failing scorer results across 12 work items · proposal `imp_...`_
```
- Heading **đúng chữ** `## Regressions addressed` (Warp contract), có trong PR body và `improvement_proposals.regression_section` (console). Mỗi `scorer_result_id` trong `improvement_failures` xuất hiện ≥1 lần; số dòng khớp `failure_count`; không phụ thuộc agent viết đúng (test cưỡng chế).
### 4.7 Audit & bất biến
`audit.Ledger.Append` (`internal/audit/ledger.go`): `self_improvement.{proposal_created,run_dispatched,proposed,pr_opened,reviewer_requested,reviewer_unresolved,reviewed,pr_merged,pr_closed,degraded,expired,failed,cancelled}`, `artifact.{created,revoked}`; `Event{WorkspaceID, TaskID:'imp:'+id, RunID, PrincipalID, Action, Outcome, ApprovalID}`. Không log email/secret. **Không thêm event type vào `work_item_events`** (giữ canonical §3.5).
**Bất biến (R16):** không code path nào từ `internal/factory/selfimprove` gọi F15 `definitions/apply|sync` hay GitHub merge; `console_proposal` accept không đổi file definition. Failing result chỉ rời rổ khi `accepted`; bị release khi rejected/failed/expired/cancelled.
## 5. Metrics
### 5.1 Công thức (window `[from,to)` UTC; tiền `USD = tenths/1000`)
| Nhóm | Field | Công thức |
|---|---|---|
| **Spend** | `total_usd` | Σ `task_budget.spent_cents`/1000, bucket `task_budget.updated_at` |
| | `inference_usd` / `compute_usd` | Σ(`spent_cents−runtime_charge_cents`)/1000 · Σ `runtime_charge_cents`/1000 |
| | `platform_usd` | Σ `runtime_ms`/3.6e6 × `platformHourlyRateUSD` (default 0; không charge budget) |
| | `background_usd` | subset: task_id `scor:%` (F18), `imp:%` (F20), hoặc task_id ∈ `benchmark_trials.task_budget_task_id` (F18); đã nằm trong total |
| | `agent_hours` / `agent_hours_avg_per_run` | Σ `runtime_ms`/3.6e6 · chia số run có charge |
| **Efficiency** | `cost_per_merged_pr_usd` | A/M; A = Σ attributed cost của PR **mở trong window**; attributed cost = tổng cost lifetime work item chứa PR ÷ số PR distinct của work item; M = số PR attributed **merged trong window**; M=0 → `null` |
| | `prs_merged_per_usd_1k` / `agent_hours_per_merged_pr` | M/(A/1000) · Σ attributed agent-hours (PR mở trong window) ÷ M |
| **Productivity** | `prs_opened` / `prs_shipped` / `prs_abandoned` | attributed: `opened_at`∈W / `merged_at`∈W / (closed unmerged ∈W) hoặc (open & `last_activity_at < as_of−7d`) |
| | `median_first_review_wait_hours` | median(`first_human_review_at − opened_at`) trên PR mở trong window |
| | `cycle_time.*_hours` (DORA) | median 4 chặng: `kickoff→PR open` (`work_items.created_at→opened_at`), `PR open→first human review`, `first human review→merge`, `kickoff→merge` |
| | `revert_rate` | `reverted_pr_count / merged_pr_count` (PR merged trong window bị PR khác revert, cùng repo) |
| **Scorers** | `overall_pass_rate` | Σ `passed=true` ÷ Σ (`passed` true+false) trên `scorer_results` `is_current` & `status='succeeded'`, bucket `completed_at`∈W |
| | `results_evaluated` / `runs_evaluated` / `by_scorer[]` | số result / distinct `run_id` / pass rate từng `scorer_slug`; `lowest_scorer`, `improving_scorers` (so window trước) |
| **Autonomy** | `human_touchpoints_per_merged_pr` | T/M; T = distinct human touchpoints gắn PR merged trong window: `factory_pr_events` (`actor_type='human'`, kind `review_submitted`/`comment`) + `work_item_events` (`type IN ('work_item.message','gate.decided') AND actor_type='human'` — F16 contract); **không đếm lại** `approval.*` audit |
| **Adoption** | `factory_share_of_merged_prs` | attributed merged PRs ÷ **tất cả** merged PRs trong window thuộc `repositories` của definition active; `factory_merged_prs`, `repo_merged_prs`, `by_repo[]`, `complete` |
| **Self-improvement** | `proposals / prs_opened / accepted / merged` | đếm `improvement_proposals` theo window; `merge_rate`; `regression_gate_pass_rate` (pass ÷ evaluated); `avg_score_gain` (trung bình `eval_summary.score_delta` trên proposal đã evaluate) |
Quy ước: metric không xác định = `null` + `coverage.notes` (không bịa 0); giữ tenths khi tính, tròn 2 chữ số chỉ khi trả; UTC; window tối đa 366 ngày.
### 5.2 Nguồn & attribution
- **Cost per work item:** `work_items.budget_task_id = task_budget.task_id` (F16: 1 `tsk_`/work item, mọi run chia sẻ); fallback `stage_runs.task_id`/`run_state.task_id`. Background: §5.1.
- **PR attribution:** `artifacts(kind='pr_link')` tạo/cập nhật → upsert `factory_pull_requests(repo,number,work_item_id,url,branch,head_sha,opened_at)`; fallback F19 branch `aegis/wi_<id>`, trailer `AEGIS-Work-Item: wi_...`. PR không attribute vẫn lưu (`factory_id NULL`) làm mẫu số Adoption.
- **PR events** (`internal/factory/metrics/prprojection.go`): subscribe normalized event hook F19 + replay `integration_deliveries` (`source='github'`, `event_kind LIKE 'github.pull_request_%'`) chống mất event; idempotent `factory_pr_events.dedupe_key`. `actor_type`: `bot` nếu `user.type='Bot'` hoặc login kết thúc `[bot]`; `agent` nếu login ∈ `x-aegis.metrics.agentLogins`; còn lại `human`.
- **Cột dẫn xuất:** `first_human_review_at` = `review_submitted` human đầu tiên (không tính `review_requested`; bỏ bot/agent); `last_activity_at` cập nhật khi `synchronize|comment|review_submitted|reopened`; `kickoff_at` = `work_items.created_at` của work item attribute.
- **Revert:** `pull_request_merged` có title `Revert "..."` hoặc body `This reverts commit <sha>` → tìm PR gốc cùng repo theo `merge_commit_sha`/`head_sha` prefix → `reverted_by_pr`, event `revert_detected`.
- **Adoption coverage:** cần F19 webhook cho **mọi** repo trong `repositories` (kể cả PR không do factory tạo). Thiếu → `adoption.complete=false`, `coverage.notes += 'adoption_partial'`.
- **Bất biến (R17):** mọi số tiền metrics lấy từ `task_budget` (nguồn duy nhất, không cộng `scorer_results.cost_tenths`/`benchmark_runs.*_cost_tenths`); run `imp:`/`scor:`/benchmark phải có `TaskBudget` trước khi enqueue. Enforced by golden `TestMetricsSingleSource`.
### 5.3 Snapshot & cache (`internal/factory/metrics/snapshot.go`)
- Key `(factory_id, granularity, window_from, window_to)`; `as_of` = thời điểm tính. `GET` dùng lại snapshot nếu `as_of > now − TTL (15 phút)` và `refresh != true`; ngược lại tính + upsert (`computed_by='on_demand'`), trả `cached:false`.
- Job hourly `metrics:rollup` (gateway tick; không dispatch run): snapshot ngày hôm qua (UTC) + rolling 30 ngày cho từng factory (`computed_by='hourly'`); giữ 90 ngày; `refresh=1` bypass TTL, throttle 1 lần/60s/factory → 429 `metrics.refresh_throttled`. Snapshot luôn tính lại được từ raw (không phải source of truth).
### 5.4 API — `GET /api/v1/factories/{id}/metrics`
Query: `from` (YYYY-MM-DD/RFC3339, default `to−30d`), `to` (default now), `granularity` `day|week|month`, `refresh=1`. Auth bearer + workspace scope (R1); factory khác workspace → 404. Response 200:
```json
{ "factory_id":"fac_...", "window":{"from":"...","to":"...","timezone":"UTC","granularity":"day"},
  "as_of":"2026-12-21T15:00:00Z", "cached":true,
  "spend":{"total_usd":123.45,"inference_usd":90.0,"compute_usd":20.0,"platform_usd":13.45,"background_usd":4.2,"agent_hours":55.3,
           "series":[{"bucket":"2026-12-01","total_usd":3.1,"inference_usd":2.0,"compute_usd":0.8,"platform_usd":0.3}]},
  "efficiency":{"cost_per_merged_pr_usd":12.3,"prs_merged_per_usd_1k":81.3,"agent_hours_per_merged_pr":4.1,
                "most_expensive_prs":[{"pr":"owner/repo#12","url":"...","cost_usd":9.1,"status":"merged"}]},
  "productivity":{"prs_opened":10,"prs_shipped":7,"prs_abandoned":1,"median_first_review_wait_hours":3.2,
    "cycle_time":{"kickoff_to_pr_open_hours":5.1,"pr_open_to_first_review_hours":3.2,"first_review_to_merge_hours":9.4,"kickoff_to_merge_hours":22.0},
    "revert_rate":0.0,"reverted_prs":0},
  "scorers":{"overall_pass_rate":0.86,"results_evaluated":120,"runs_evaluated":95,
    "lowest_scorer":{"slug":"test_quality","pass_rate":0.71},"improving_scorers":["efficiency"],"by_scorer":[{"slug":"test_quality","pass_rate":0.71,"results":30}]},
  "autonomy":{"human_touchpoints_per_merged_pr":1.8,"total_human_touchpoints":13,"merged_prs":7},
  "adoption":{"factory_share_of_merged_prs":0.62,"factory_merged_prs":7,"repo_merged_prs":11,"complete":true},
  "self_improvement":{"proposals":3,"prs_opened":2,"accepted":1,"merged":1},
  "coverage":{"notes":["spend_bucketed_by_charge_time"]} }
```
## 6. Artifacts & preview URL
### 6.1 Kinds (`artifacts.kind`)
| Kind | Lưu | Bắt buộc | `meta` |
|---|---|---|---|
| `plan` | blob (md) hoặc JSON `content` | `work_item_id` | `{step?,version?}` |
| `screenshot` | blob `image/png`/`jpeg`/`webp` (sniff) | `work_item_id` | `{width?,height?,caption?}` |
| `recording` | blob `video/mp4`/`webm` | `work_item_id` | `{duration_ms?,thumbnail_artifact_id?}` |
| `report` | blob (md/pdf) hoặc `url` | `work_item_id` | `{schema?:'aegis.improvement_result.v1',…}` |
| `pr_link` | `url` + `meta` | `work_item_id` (hoặc `improvement_id`) | `{url,repo,number,branch,head_sha}` (F19 contract) |
| `preview_url` | `url` + `meta` (không tải nội dung) | `work_item_id` | `{label,scope:'private'/'team',expires_at,sandbox_id?}` |
### 6.2 API
| Method + path | Mô tả |
|---|---|
| `GET /api/v1/factories/{id}/artifacts` **anchor** | list; `?work_item_id=&kind=&limit≤200&cursor=` → `{items:[...],next_cursor}`; mặc định bỏ `revoked_at` |
| `POST /api/v1/factories/{id}/artifacts` * | upload/link. `multipart/form-data`: `kind`,`file`,`work_item_id?`,`stage_run_id?`,`title?`,`description?`,`meta`; hoặc JSON cho link/text: `{kind,work_item_id?,title?,url?,content?,meta}` → 201 `{artifact}`; `Idempotency-Key` → 200 artifact cũ |
| `GET /api/v1/artifacts/{id}` * | metadata (workspace-scoped; khác workspace → 404) |
| `GET /api/v1/artifacts/{id}/content` * | stream blob (auth; `Content-Type` lưu, `X-Content-Type-Options: nosniff`, `Content-Disposition: attachment` trừ image/video; `Range`); link kind → 302 `url` nếu còn hiệu lực |
| `POST /api/v1/artifacts/{id}/revoke` * | set `revoked_at`; creator/admin; audit `artifact.revoked`; content sau đó 410 |
| `POST /api/v1/artifacts/{id}/purge` * | *(Bổ sung 2026-12-23 — Zite `delete-uploaded-files`)* xóa vật lý blob khỏi `BlobStore` + đánh dấu `purged_at` (admin-only, tách khỏi retention backup để tuân thủ xóa dữ liệu mật/GDPR); audit `artifact.purged` |
- Link work item: `work_item_id` phải thuộc `factory_id` (sai → 400 `artifact.work_item_mismatch`); `improvement_id` hợp lệ → evidence proposal. Upload bằng capability token run hoặc bearer người dùng — cùng auth group `/api/v1` (R1). Khi `pr_link` được upload → `upsertPR` idempotent theo `(repo,number)`.
- Giới hạn: 1 artifact ≤ **50 MiB** (`AEGIS_ARTIFACT_MAX_BYTES`), text/json ≤1 MiB; vượt → 413. Console hiển thị artifact dưới work item/run (F16/F17 screens) + proposal; ảnh/video dùng `/content`, link mở `url`.
### 6.3 Storage, redaction, bảo mật
- `internal/factory/artifact/store.go` + `BlobStore` interface; v1 `LocalBlobStore` root `AEGIS_ARTIFACT_DIR` (default `./data/artifacts`), path content-addressed `ab/cd/<sha256>`; Postgres giữ metadata. S3/MinIO = follow-up cùng interface. HA nhiều gateway replica cần shared volume/S3 (rủi ro §13).
- Text (`plan`,`report` md) qua `internal/redact` trước khi lưu (`meta.redacted=true`). Từ chối MIME nguy hiểm (`text/html`, `image/svg+xml`, script) → 415 `artifact.unsupported_media_type`; không tin header client: sniff + allowlist theo kind. `preview_url.url` chỉ `https://` (hoặc loopback dev); không fetch server-side (chống SSRF).
- **Bất biến (R18):** content artifact chỉ phục vụ sau auth + workspace scope (R1), `nosniff`, allowlist MIME; không route public, không SSRF. Enforced by `tests/authz/f20_routes_auth_test.go` + `TestArtifactMIME`.
### 6.4 Preview URL — deferred (F20.1)
v1 **chỉ** ghi `preview_url` artifact (url/label/scope/expires_at), list/get/revoke; **không** dựng tunnel/proxy/auth-cookie hay tự phát hiện port trong sandbox (node-daemon container-per-run không có ingress; cần port discovery + outbound tunnel `internal/router/tunnel.go` pattern + authz scope). Contract để dành: tạo artifact kind `preview_url`; revoke khi hết hạn; F20.1 thêm proxy `/preview/{art_id}/...` với scope `private|team`. Ghi rõ trong docs để không ai tưởng đã có serving.
## 7. API + MCP + console
| Method | Path | Phase | Response chính |
|---|---|---|---|
| GET | `/api/v1/factories/{id}/metrics` | anchor | §5.4 envelope |
| GET | `/api/v1/factories/{id}/improvements` | anchor | `{items:[summary],next_cursor}`; `?status=&worker_slug=&limit≤200&cursor=` |
| GET | `/api/v1/factories/{id}/artifacts` | anchor | §6.2 |
| GET | `/api/v1/improvements/{id}` | * | proposal + `regressions[]` (join `scorer_results`) + `approval_id` + `diff_patch` |
| POST | `/api/v1/factories/{id}/improvements` | * | manual Run now (admin/owner) → 202 |
| POST | `/api/v1/factories/{id}/artifacts`; GET/POST `/api/v1/artifacts/{id}` (+`/content`,`/revoke`) | * | §6.2 |
| POST | `/api/v1/approvals/{id}/decision` | F5 (tái dùng) | approve/deny → proposal accepted/rejected (hook F20) |
| GET/PUT | `/api/v1/workspaces/{id}/spend-limits` | * (`F20-Δ1`) | đọc/cập nhật `default_limit_usd` và override per principal (`use_default\|unlimited\|custom_limit`, `0`=khóa); admin-only; audit `spend_limit.updated` |
- Mount theo pattern `RegisterAutomationRoutes` (`internal/router/automation_routes.go`) hoặc thêm vào `RegisterRoutes` (`internal/router/http_router.go`); file đề xuất `internal/router/factory_f20.go`. Mọi handler sau `auth.RequireBearerHandler` + `audit.RecordMiddlewareFor(ledger)`; không route ngoài auth trừ `/healthz` (R1); lỗi `{"error":"<code>","message":"..."}`.
- **MCP (bổ sung — anchor §3.8 chưa chốt tool F20):** `aegis_factory_metrics` (`{factory_id,from?,to?,granularity?}` → §5.4 envelope) và `aegis_improvement_list` (`{factory_id,status?,limit?}` → `{items}`), read-only, workspace từ token context. Đăng ký `MCPRegistry.Register` (`internal/router/mcp_tools.go`), mount `RegisterMCPToolRoutesWithPolicy` → **PolicyGate R13**; file `internal/router/mcp_factory_f20.go`. **Không** thêm MCP tool ghi artifact/duyệt proposal v1 (binary không hợp JSON-RPC; duyệt phải qua người/approval). Lỗi MCP: `-32602` invalid params, `404 factory.not_found`, `403 policy_gate_denied` (R13).
- **Console minimal:** `admin-console/src/screens/FactoryMetrics.tsx` (`/factories/:id/metrics`; 6 tab/tables, range 7/30/90 ngày, `null → —`, hiện `coverage.notes`; `admin-console/src/api/metrics.ts`) và `FactoryImprovements.tsx` (`/factories/:id/improvements`; list status/worker/target/failure_count/PR link hay Approve/Deny, nút **Run now**, drawer `summary_md` + `regression_section` + scorer results; `admin-console/src/api/improvements.ts`). Đăng ký route `admin-console/src/App.tsx`; vitest `admin-console/tests/unit/`.
## 8. Luồng xử lý (end-to-end)
```
scorer_results(passed=false) ──tick 60s──► eligibility query ──► proposal(queued) + claim ≤50 failures
        │                                                               │
        │                                      DispatchTask(TaskID='imp:'+id, Lane=slow, budget) qua queue.Enqueue
        │                                                               └─► node-daemon self_improve.mjs
        │                                                                      ├─ definition_pr: push branch → result artifact
        │                                                                      └─ console_proposal: diff only
        ▼                                                                              │
  audit ledger ◄── mọi transition ◄── propose.go ◄── result artifact ──► CreatePullRequest + RequestReviewers (F19)
                                                           │                hoặc capability.Approval (F20)
                                                           ▼
                              GitHub normalized events (F19) ──► factory_pr_events / factory_pull_requests
                                                           │                │
                                                           ▼                ▼
                                   proposal accepted/rejected          metrics query/snapshot ──► GET /metrics
```
## 9. Ma trận lỗi
| Tình huống | HTTP / trạng thái | Ứng xử |
|---|---|---|
| Body manual run sai (`trigger != "manual"`, JSON hỏng) | 400 | `improvements.bad_request` |
| `x-aegis.selfImprovement` sai (enum/range/emails) | 422 `definitions/validate` | F15 trả lỗi §2.4; definition không apply |
| `mode=definition_pr` thiếu git/GitHub | 422 validate; runtime gặp lại → degrade | audit `degraded`, tạo `console_proposal` |
| Đã có proposal active cùng worker | tick no-op | partial unique; không enqueue |
| Dispatch fail / set budget fail | proposal `failed` | `dispatch_failed`/`budget_setup_failed`; release; audit |
| Run failed/orphaned/timeout, thiếu result, validation fail | proposal `failed` | reason; release; audit |
| Regression gate fail (`score_delta` thấp hoặc có regression) | proposal `failed` | `failure_reason='regression_gate_failed'`; lưu `eval_summary`; release; không mở PR |
| Hết budget giữa run | run `failed`, proposal `failed` | `budget_exhausted`; không vượt cap |
| GitHub 403/429 tạo PR | retry 3 backoff (idempotent theo branch) | vẫn lỗi → failed `pr_create_failed`; release |
| reviewer không map được | PR vẫn mở | `reviewer=null`, audit `reviewer_unresolved` |
| Agent tự duyệt / người ngoài pool | 403 | `AuthorizeDecision` + F20 guard; proposal không đổi |
| approval hết TTL | proposal `expired` | release; audit |
| metrics `from>to` / range >366d / granularity sai | 400 / 422 | `metrics.bad_range` / `metrics.range_too_large` |
| factory không tồn tại / khác workspace | 404 | `factory.not_found` |
| `refresh=1` quá nhanh | 429 | `metrics.refresh_throttled` |
| 0 merged PR / thiếu cost | 200 | field `null`, `coverage.notes` |
| artifact quá size / sai MIME | 413 / 415 | `artifact.too_large` / `artifact.unsupported_media_type` |
| artifact cross-workspace / work_item khác factory | 404 / 400 | `artifact.not_found` / `artifact.work_item_mismatch` |
| artifact đã revoke / upload trùng Idempotency-Key | 410 / 200 | `artifact.revoked` / trả artifact cũ |
## 10. Test plan
- **Unit Go selfimprove** (`internal/factory/selfimprove/*_test.go`): eligibility (threshold 25, age 7d, opt-in scorer, `is_current`, `succeeded`, `passed=false`, release sau reject); `worker_slug NULL→_task`; cap 50; state machine; reviewer selection 4 pool (seeded); config validation §2.4; `Regressions addressed` renderer (heading đúng, đủ từng `scor_`, deterministic); degrade; budget-exhausted; prompt coi reasoning là data.
- **Unit Go metrics** (`internal/factory/metrics/*_test.go`): golden fixtures spend split (inference/compute/platform; runtime subset không cộng đôi); cost per merged PR (`M=0→null`); median + DORA 4 chặng; revert; autonomy (dedupe human touchpoint, bỏ bot/agent, không đếm approval audit lần 2); adoption partial; scorer pass rate weighted; boundary `[from,to)`; snapshot TTL/refresh/upsert; PR projection idempotent; actor_type bot/agent/human.
- **Unit Go artifacts** (`internal/factory/artifact/*_test.go`): kind rules; 413; MIME sniff 415; sha256 dedupe; redact text; revoke→410; idempotency; work_item mismatch; headers/no-sniff; cross-workspace 404.
- **Integration** (`tests/integration/f20_self_improvement_test.mjs`): fake GitHub adapter + fake enqueuer: threshold → `DispatchTask` qua `queue.Enqueue` đúng 1 lần → result artifact → `CreatePullRequest` (body có `## Regressions addressed` + mọi `scor_` link) → **không** gọi merge/`definitions/apply`; `pr_merged`→accepted; `pr_closed`→rejected+release; console → approval → approve→accepted **không đổi definition bytes**; agent approve 403; `tests/integration/f20_metrics_test.go` seed DB → snapshot khớp; `tests/integration/f20_artifacts_test.go` upload→link→content→revoke→410; `tests/authz/f20_routes_auth_test.go` anonymous 401 mọi route mới, cross-workspace 404.
- **Load-bearing:** thêm R16–R18 vào `docs/architecture/load-bearing-rules.md`; `tests/integration/load_bearing_rules_test.mjs` kiểm `Enforced by` trỏ file thật. **Console:** `admin-console/tests/unit/FactoryMetrics.test.tsx` (null→—, tabs), `FactoryImprovements.test.tsx` (list, Run now, approve/deny).
- Chạy: `go test -race ./...`, `make lint`, `gitnexus detect_changes()` trước commit.
## 11. Acceptance criteria
- [ ] **AC1** — Definition không `x-aegis` validate + chạy như cũ; có `x-aegis.selfImprovement` hợp lệ vẫn pass validator Open Factory Spec v0.2.0. (`TestSelfImprovementConfigValid`)
- [ ] **AC2** — Opt-in scorer + 25 failure `passed=false` (hoặc 1 failure 7 ngày, hoặc Run now) → đúng 1 proposal + 1 `DispatchTask` qua `queue.Enqueue`; tick lại không trùng. (`f20_self_improvement_test.mjs`)
- [ ] **AC3** — Run tốn budget (hết cap → `budget_exhausted`); spend thấy ở `background_usd`/`imp:*`. (`f20_metrics_test.go`)
- [ ] **AC4** — `definition_pr`: PR thật qua adapter F19, body có `## Regressions addressed` link **từng** `scor_`; reviewer theo `reviewerType`; **không** lời gọi merge/apply trong package selfimprove. (R16, `f20_self_improvement_test.mjs`)
- [ ] **AC5** — `console_proposal`: approval `Action='factory.improvement'`; approve→accepted / deny→rejected; agent 403; accepted **không** sửa definition (so sha). (`f20_self_improvement_test.mjs`)
- [ ] **AC6** — `rejected/failed/expired/cancelled` release failures → tick sau gom lại được; `accepted` giữ claim. (`TestReleaseFailures`)
- [ ] **AC7** — Metrics đủ 6 nhóm + self_improvement, đúng công thức §5.1 trên golden fixture, `null` khi không xác định, snapshot TTL/refresh; 400/404/422/429 đúng. (`f20_metrics_test.go`)
- [ ] **AC8** — PR projection idempotent; `first_human_review_at` bỏ bot/agent; DORA medians, revert, autonomy dedupe; Adoption `complete=false` khi thiếu coverage. (`TestPRProjection`, `TestAutonomy`, `TestAdoption`)
- [ ] **AC9** — Artifacts: upload (multipart+JSON), list filter, content auth, revoke 410, 413/415, cross-workspace 404, `pr_link` upsert PR, `preview_url` record. (`f20_artifacts_test.go`, `f20_routes_auth_test.go`)
- [ ] **AC10** — Mọi route mới sau auth (anon 401), audit mọi proposal transition, 2 MCP tool qua PolicyGate R13. (`f20_routes_auth_test.go`)
- [ ] **AC11** — Console render; R27–R29 + R31 (regression gate fail-closed khi bật) có `Enforced by`; `go test -race ./...`, `make lint` xanh.
- [ ] **AC12** — Khi `regressionGate.enabled=true`: proposal qua `evaluating` (gọi F18 Candidate Diff Benchmark), fail khi có regression (`regression_gate_failed`, không tạo PR), pass thì đính kèm bảng `## Evaluation comparison (Before vs After)` và ghi `harness_components` đầy đủ (`prompt|skill|router|tool_config|app_code`).
## 12. Task breakdown (ước lượng ~19–20 person-days ≈ 2 tuần)
| # | Task | Output | Est |
|---|---|---|---|
| 1 | Migration 0021 + models/store | 6 bảng + view + index; `selfimprove/store.go`, `metrics/store.go`, `artifact/store.go`, `metrics/prstore.go` | 2d |
| 2 | Definition extension + validate | parse `x-aegis.selfImprovement`, scorer opt-in, `self-improvement/agent.md`; §2.4 | 1d |
| 3 | Eligibility + tick + manual | query, lock, claim ≤50, claim/release, `POST .../improvements` | 1.5d |
| 4 | Follow-up run | dispatch, budget, prompt, `node-daemon/executors/self_improve.mjs`, result artifact | 2d |
| 5 | Proposal → Regression Gate F18 → PR/console + reviewer + full-harness schema | F18 diff benchmark hook, F19 adapter calls, reviewer pool, degrade, state machine, webhook hook | 2.5d |
| 6 | Review qua approval broker | tạo approval, guard pool, decision hook, `dev_` evidence | 1d |
| 7 | PR projection + attribution | `factory_pull_requests`/`factory_pr_events`, `pr_link` upsert, fallback, revert | 1.5d |
| 8 | Metrics formulas + snapshot + API | queries §5.1, rollup, envelope, coverage, cache | 2.5d |
| 9 | Artifacts | blob store local, upload/list/content/revoke, redact, limits | 1.5d |
| 10 | Preview URL record-only + docs | kind, revoke, deferred note | 0.5d |
| 11 | Console minimal | FactoryMetrics + FactoryImprovements + api + route + vitest | 1.5d |
| 12 | Tests + R16–R18 + docs | unit/integration/authz + load-bearing + README | 1.5d |
| 13 | Hardening/review/buffer | race, lint, detect_changes, bugfix | 1d |
## 13. Rủi ro & câu hỏi mở
**Rủi ro:**
1. **Double-count** giữa `task_budget` và `scorer_results.cost_tenths` → chỉ dùng `task_budget` (F20-D6), golden test chặn.
2. **Attribution** khi work item nhiều PR/run: cost chia đều theo PR của work item (Warp-style); PR không `pr_link` có thể untracked → stage phải tạo `pr_link`; improvement run là `imp:*` (background, không vào cost per merged PR).
3. **Adoption thiếu mẫu số** → `complete=false` thay vì báo sai; cần F19 webhook cho all repos.
4. **Cost time-bucketing** theo `task_budget.updated_at` (lần charge cuối) — chỉ gần đúng theo thời điểm charge; muốn chính xác theo run cần event cost có timestamp từ F17 (câu hỏi 5).
5. **Prompt injection** qua `scorer_results.reasoning` → coi là data, escape/quote, giới hạn; run vẫn qua container envelope + tool policy + budget + không quyền merge.
6. **Vòng lặp proposal**: reject → release → tick lại ngay; thêm cooldown tối thiểu (đề xuất 6h cho cùng `(worker, scorer_slug)` sau reject; hằng số, cấu hình sau).
7. **Artifact local disk** không chia sẻ nhiều gateway replica (HA cần volume chung/S3); nội dung nhạy cảm → redact text, audit; chưa có TTL xoá blob (follow-up).
8. **Mất webhook** → replay `integration_deliveries` (TTL payload 30 ngày của F19) giới hạn backfill → ghi coverage. **Email trong definition** (`reviewerEmails`) là dữ liệu cá nhân: không vào audit/PR body.
**Câu hỏi cần lead chốt / mâu thuẫn:**
1. **`x-aegis` placement (mâu thuẫn anchor §1 D5):** anchor gọi "tham số `selfImprovement`" nhưng Open Factory Spec v0.2.0 không có field này và validator strict từ chối top-level. F20 chốt `x-aegis.selfImprovement`; nếu lead muốn top-level Warp-compatible → phải nới D1 (không khuyến nghị). `self-improvement/agent.md` cũng là extension path ngoài directory layout spec.
2. **Ownership `artifacts`:** xác nhận F16/F17/F18/F19 không tạo bảng `artifacts` trong 0017–0020 (F20 giữ trong 0021).
3. **F16/F18 contract:** đã chốt: F16 không có built-in blueprint snapshot ⇒ F20 dispatch thẳng (D3), không tạo work item; F18 `subject_kind` + `worker_slug` + `scor:` prefix; F19 dùng `integration_deliveries` + adapter. Còn lại: xác nhận thứ tự apply migration 0021 sau 0016–0020 và việc hook quyết định approval (F5 handler gọi callback F20) nằm trong phạm vi F20.
4. **Default `mode=console_proposal`, `reviewerType=admins`** — Warp default admins; `mode` mới. Nếu lead muốn mặc định `definition_pr` → đổi F20-D2.
5. **Duyệt `console_proposal` qua approval broker** (`Action='factory.improvement'`, TTL 14 ngày) thay route riêng — xác nhận; TTL hợp lý? **Spend bucket** theo `task_budget.updated_at` chấp nhận (kèm coverage note) hay F17 phải ghi timestamp cost/run?
6. **Preview URL:** chấp nhận v1 record-only (không serving) + F20.1 riêng?
7. **Metrics semantics:** F20 theo Warp: `cost_per_merged_pr` = attributed cost của PR **mở trong window** ÷ PR **merged trong window** (không cùng cohort). Confirm hoặc đổi same-cohort.
8. **`x-aegis.metrics` + `x-aegis.selfImprovement.budgetUSD`** là khoá extension mới ngoài danh sách anchor §3.2 — chốt để F15/F17 bổ sung loader.
## 14. Tham chiếu code
| Khu vực | File / symbol |
|---|---|
| Route/auth/audit | `internal/router/http_router.go` (`RegisterRoutes`: group `/api/v1` + `auth.RequireBearerHandler` + `audit.RecordMiddlewareFor`); mẫu mount `internal/router/automation_routes.go` (`RegisterAutomationRoutes`); `internal/router/approval.go` (`POST /approvals/:id/decision`); `internal/approval/decision_auth.go`; `internal/capability/state.go` (`Approval`). |
| MCP + policy gate | `internal/router/mcp_tools.go` (`MCPRegistry.Register`, `RegisterMCPToolRoutesWithPolicy`); `internal/router/mcp_server.go`; `internal/router/policy_gate.go` (R13). |
| Dispatch/queue/budget | `internal/queue/scheduler.go` (`DispatchTask{WorkspaceID,PrincipalID,TaskID,RunID,Lane,Prompt,Engine,Context}`, `Enqueue`); `internal/budget/postgres.go` (`SetLimit/TryCharge`); `internal/budget/run_accounting.go` (`RunAccountant.Observe`, `TenthsPerUSD=1000`); `internal/budget/runtime.go`; `db/migrations/0012_task_budget.sql`, `0013_budget_runtime.sql`; `0014_run_state.sql`; `internal/cluster/postgres_run_state.go`. |
| Audit/SSE/automation | `internal/audit/ledger.go` (`Ledger.Append`), `internal/audit/postgres.go`; `internal/stream/sse.go` (`Hub.Subscribe`, `Handler.ServeSSE`); `internal/automation/automation.go` (`OccurrenceLocker`, `OccurrenceID`); `internal/automation/fire.go`; `db/migrations/0015_automations.sql`; `internal/redact/redact.go`; `internal/idempotency`. |
| Execution | `node-daemon/daemon.mjs` (dispatch/NATS/container envelope); `node-daemon/executors/sdlc.mjs` (worktree/plan/code/test/pr); `node-daemon/executors/engine_matrix.mjs` (R6); mới: `node-daemon/executors/self_improve.mjs`. |
| Console/tests/docs | `admin-console/src/App.tsx`, `admin-console/src/screens/*.tsx`, `admin-console/src/api/*.ts`, `admin-console/tests/unit/`; `tests/integration/`, `tests/authz/`, `tests/integration/load_bearing_rules_test.mjs`; `docs/architecture/load-bearing-rules.md`; `Makefile` (`make lint`); F13 style `docs/superpowers/specs/2026-09-15-aegis-f13-automations-design.md`; sibling F18/F19 specs. |

---
*Hết F20. Plan implement (writing-plans) viết riêng sau khi spec được duyệt. Mục `*` = bổ sung có chủ đích ngoài anchor; câu hỏi chốt ở §13.*
