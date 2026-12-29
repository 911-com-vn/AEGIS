# F17 — Workers + Skills + Model Router (AEGIS Software Factory)

> **Ngày:** 2026-12-21 · **Spec-Rev:** `2026-12-26.2` · **Impl-Rev:** `2026-12-26.2 (v1 + Δ1–Δ26, Δ28, Δ29 — 530/530 OpenBot+Orca + Δ3 ACP onPermission)` · **Phase:** F17
> **✅ Deltas đã implement (Pending Deltas: none):** `F17-Δ1–Δ3` (kể cả P1/P2 cầu nối ACP `onPermission` NATS request-reply) · `F17-Δ4` (`10`) + `F17-Δ5` (`20`) · `F17-Δ6`–`Δ10` + Wave 6 (`#1`–`#100`) · `F17-Δ11`–`F17-Δ15` (`#101`–`#200`, §23) · `F17-Δ16`–`F17-Δ20` (`#201`–`#300`, §24) · **`F17-Δ21`–`F17-Δ26` Waves K–P (`#301`–`#500`, §25).** Xem kiểm toán 530 hạng mục tại `docs/upstream-reports/openbot-orca-wiring-audit.md`.
> **F17-Δ28 (engine không có công cụ, 2026-12-26):** engine `deepseek` chỉ trả lời bằng văn bản. Bước của worker `workerRole: implement` chạy trên engine này bị từ chối với `E_ENGINE_NO_TOOLS` (dry-run cảnh báo, work item `blocked`, không tạo run). Các bước khác vẫn chạy, và prompt nói rõ model không đọc, chạy hay sửa được file. Phát hiện khi chạy với model thật: nó báo đã viết test và sửa lỗi dù không có công cụ. Vai trò `custom` không bị chặn.
>
> **F17-Δ29 (chi phí DeepSeek, 2026-12-26):** executor `deepseek` yêu cầu `usage` trong luồng và báo `cost_usd` một lần cho mỗi run, nên trần ngân sách và hạn mức chi tiêu áp dụng được. Giá mặc định là giá giờ cao điểm, không trừ cache (USD/1M token vào, ra): `deepseek-flash` 0,30 và 1,20; `deepseek-v4-pro` và model lạ 1,32 và 3,96. Số liệu lấy từ bảng giá của bên thứ ba (tháng 12/2026), chưa đối chiếu được với trang của DeepSeek; ghi đè trên node bằng `DEEPSEEK_PRICE_INPUT_PER_1M` và `DEEPSEEK_PRICE_OUTPUT_PER_1M`. Run đứt giữa chừng được ước lượng từ độ dài văn bản. Trần chỉ chặn run kế tiếp, không dừng run đang chạy.
> **Contract anchor:** [2026-12-21-aegis-software-factory-spec-index.md](2026-12-21-aegis-software-factory-spec-index.md) — D1–D7, §3.2, §3.6–3.10.
> **Phụ thuộc:** F15 (definition + snapshot + validate), F16 (work item, blueprint, stage dispatch). **Migration:** `db/migrations/0018_worker_runtime.sql`.
> **Chuẩn ngoài:** Open Factory Spec v0.2.0 (OFS) §2, §4, §5.2 + `schemas/worker.schema.json`; Agent Skills `SKILL.md`; Warp `routers/<name>.yaml`.
> **Code refs:** `internal/queue/scheduler.go` (`DispatchTask`), `internal/router/http_router.go`, `internal/router/tunnel.go`, `internal/cluster/node_registry.go`, `node-daemon/executors/engine_matrix.mjs`, `node-daemon/tool_policy.mjs`, `node-daemon/env_allowlist.mjs`, `node-daemon/daemon.mjs`, `node-daemon/agent-run.mjs`, `docs/architecture/engine-provider-matrix.md`.

## 0. Mục tiêu

- Biến `workers/<name>/worker.md` + `skills/` + `routers/<slug>.yaml` thành **cấu hình thực thi được**: resolve → snapshot → prompt → `DispatchTask` → run hiện có (không tạo hệ run thứ hai — anchor §3.10.1).
- **Tương thích 100% OFS v0.2.0** (D1): worker/router/skill hợp lệ theo OFS phải validate được và chạy; mọi thứ AEGIS thêm nằm trong `x-aegis`.
- Giữ governance: worker snapshot bất biến per work item (D3), budget không bị nâng, profile `readonly` fail-closed (R11), credential chỉ qua `env_allowlist`.
- Kiểm chứng được: chạy một stage F16 → `worker_invocations` có `engine/model/profile/prompt_sha256/router_decision`; `GET /api/v1/workers` trả effective view.

## 1. Phạm vi

**In:** resolve/validate worker config (OFS + `x-aegis`), worker snapshot per work item, skill discovery/validation/activation, model router resolution + decision record, prompt composition (thứ tự + token budget), mở rộng `DispatchTask`, `runnerLabels` → node match, `GET /api/v1/workers`.
**Out:** soạn/ghép stage prompt + blueprint transitions (F16); runner definition/storage (F15/F19); LLM-classifier cho router (F18); scorer/benchmark (F18); self-improvement + skill PR (F20 — defer); MCP server runtime mới; secret vault; thêm engine (task engine matrix riêng); redesign console.

## 2. Quyết định khóa F17 (bổ sung D1–D7 anchor)

| ID | Quyết định | Hệ quả |
|---|---|---|
| **W1** | Worker definition = đúng OFS 0.2.0 `workers/<name>/worker.md`; F17 không thêm core field. Body Markdown = `instructions`. OFS **không có** core field `skills` hay `tools`: skills theo directory (worker-scoped + shared), tool policy qua `x-aegis.profile`. | Core schema giữ strict; `x-` mở. Không đặt `skills:` / `tools:` vào frontmatter. |
| **W2** | Binding AEGIS nằm trong `x-aegis` (factory root, `workerDefaults`, worker, stage). Kế thừa factory → `workerDefaults` → worker, key-by-key; object/list **thay thế** toàn bộ. Conflict cùng một object giữa core `model/harness` và `x-aegis.engine/model/profile` → `E0519_HARNESS_CONFLICT` (F15). | F15 validate shape; F17 resolve chuỗi kế thừa. Cross-level: `x-aegis` thắng core (ghi rõ §3.3). |
| **W3** | **Worker snapshot = per work item × worker**, bất biến, gắn `definition_id` (`fdef_`), gồm effective config + instructions + skill bodies + digest. Tạo idempotent lúc work item tạo (lazy fallback lần dispatch đầu). | Đổi definition không ảnh hưởng work item đang chạy (D3); biết đúng prompt nào đã dùng. |
| **W4** | Router là `routers/<slug>.yaml` (top-level duy nhất `x-aegis`) theo shape Warp `name/type/default/routing` + `x-aegis.rules` deterministic first-match (`taskClass`, `stage`, `model`, `workerRole`). `default` là fallback bắt buộc. F17 **không** gọi LLM classifier. | `type: prompt` không có `x-aegis.rules` → dùng `default` (decision ghi `via:"default"`). |
| **W5** | Prompt composition do **F17 sở hữu**; F16 cung cấp stage prompt đã resolve. Thứ tự cố định; token cap; không cắt worker instructions/stage prompt; grounding ở cuối, bọc `<aegis-context trust="knowledge">`. | Vượt cap → `E_PROMPT_TOO_LARGE` trước enqueue. |
| **W6** | Skills: discover từ `skills/` + `workers/<name>/skills/`; worker-scoped thắng khi trùng tên; catalog (name+description) luôn bơm; body nạp deterministic khi tên được nhắc hoặc description khớp token, tối đa 3 skill. | Không cần LLM để chọn skill; `allowed-tools` không cấp quyền. |
| **W7** | `DispatchTask` thêm `Profile`, `Model`, `ReasoningLevel`, `RunnerLabels`, `WorkerInvocationID`. Sửa lỗi `POST /runs` parse `profile` rồi bỏ (http_router.go:133 vs 251-263). | Daemon đọc `d.profile` (đã có); thêm `d.model` / `d.reasoning_level`. |
| **W8** | `readonly` fail-closed **sau** router: engine chọn cuối phải có `toolRestriction != none`. F17 default: role `review`/`verify` → `readonly`; còn lại unrestricted (v1 chưa có giá trị tắt — Q4b). | `E_PROFILE_UNSUPPORTED` trước enqueue; không chạy unrestricted. |
| **W9** | Budget: F17 **không gọi SetLimit**. `x-aegis.budget.maxUsdPerTask` của worker = **sub-ceiling** của invocation: `cap = min(work_item.budget_limit_tenths, maxUsdPerTask×1000)`; trước dispatch nếu `Spent(budget_task_id) ≥ cap` → `E_BUDGET_EXHAUSTED`. | Không thể nâng trần task; F16/budget vẫn sở hữu trần. |
| **W10** | `x-aegis.runnerLabels` (∪ label(s) của runner F15) → tập label yêu cầu; gateway chỉ chọn node có đủ label. Node khai báo labels qua tunnel `identity`. | Không node khớp → không dispatch (retry rồi failed; §11). |
| **W11** | API: `GET /api/v1/workers?factory_id=…` read-only, sau auth; **không thêm MCP tool** ở F17. | MCP registry + PolicyGate R13 giữ nguyên. |
| **W12** | "Improve a skill from observed failures" **defer F20**; F17 chỉ đảm bảo `skills[].sha256` trong snapshot để F20 neo. | Không có write path mới vào definition. |
| **W13** | **Tiered Sandbox Isolation & Warm Pool** *(bổ sung 2026-12-22 từ Microsoft AI Agent Platform)*: thêm `x-aegis.isolation` (`container`\|`gvisor`\|`microvm`, default `container`) kế thừa factory→workerDefaults→worker; node-daemon hỗ trợ pre-warmed sandbox pool (`AEGIS_SANDBOX_WARM_POOL_SIZE`, default 0). | Chọn mức cô lập nhẹ nhất đáp ứng rủi ro; giảm cold-start cho stage ngắn/F18 trial; workspace `sovereign` có thể cưỡng chế ≥ `gvisor`. |
| **W14** | **External Egress Broker & Per-Run Workload Identity** *(bổ sung 2026-12-22)*: tùy chọn `x-aegis.egressBroker` (`enabled`, `injectCredentials`, `enforceNetworkPolicy`). Khi bật, container **không** nhận API key thật mà chỉ nhận short-lived `AEGIS_WORKLOAD_TOKEN` (JWT gắn `run_id`/`authority_chain`) gọi qua host/sidecar broker ngoài sandbox; broker kiểm tra policy + inject credential thật. | Đóng lỗ hổng lộ credential trong sandbox (§11.2.2), giải quyết `mcpServers`/`networkPolicy` per-run (Q5), thay thế xác thực bằng IP container. |
| **W15** | **Hybrid Local/SLM ↔ Cloud Routing** *(bổ sung 2026-12-22)*: router `x-aegis.rules` hỗ trợ `when.complexity` và target `tier` (`local`\|`cloud`) để phân tuyến tác vụ thường ngày về model cục bộ/VPC và tác vụ phức tạp lên cloud model, ghi `tier` vào `router_decision`. | Cân bằng chất lượng, độ trễ và chi phí token ngay ở tầng router deterministic. |
| **W16** | **Semantic Model Tiers (`tier:<slug>`)** *(bổ sung 2026-12-23 — Zite `ai-fields`/`model-selection`)*: cho phép `model` dùng bí danh tier ổn định (`tier:local-fast`, `tier:mini`, `tier:pro`, `tier:max`) được map tập trung qua env Gateway `AEGIS_MODEL_TIERS` (JSON `{tier: {engine?, model, tierKind: "local"|"cloud"}}`). | Đổi/nâng cấp model toàn tổ chức tại 1 chỗ khi provider retire model cũ mà không phải sửa từng `worker.md`/`scorer.md`/`ws_fields`. |
| **W17** | **Hybrid Native + ACP Flavor Harness** *(bổ sung 2026-12-23.3 — `openbot-hub/openbot`)*: giữ đường native cho `claude` (`stream-json`/hooks) và `codex` (CLI/`app-server`), còn mọi agent nói ACP (`opencode`, `antigravity`/AGY, `goose`, `qwen`, `omp`, `kiro`, `claude_acp`) chạy qua **một** `runACPAgent` duy nhất kết hợp bảng `ACP_FLAVORS` data-driven (`node-daemon/executors/acp_flavors.mjs`). Không phá vỡ R6 `engine_matrix.mjs` Go parity. | Tách toàn bộ quirk theo engine (`sessionNotFound`, `retryUpdate`, `toolPlan`, `textToolCallFailure`, `emptyAnswerFailure`, `sessionMeta`, `childSessionUpdates`) khỏi lõi JSON-RPC; thêm CLI ACP mới chỉ cần thêm 1 preset + 1 flavor. |
| **W18** | **ACP Resilience & Fake-Success Guards** *(bổ sung 2026-12-23.3)*: bắt buộc request/response correlation theo JSON-RPC `id`, NDJSON buffer có `maxLineBytes` (4 MiB), `initialize` → `session/load|session/new` → `session/prompt`, process-group cleanup (`SIGTERM`→`SIGKILL`), stall watchdogs tách giai đoạn (`firstUpdate`/`turnStall`/`openToolStall`/`compactionStall`), loop breaker (5 tool lỗi liên tiếp hoặc 8 bước lặp chu kỳ 3), và đánh `FAILED` khi model in tool-call dưới dạng text hoặc trả lời rỗng sau reasoning. | Chấm dứt các lỗi `COMPLETED` giả, treo container vô hạn, rò rỉ tiến trình con, và OOM do dòng JSONL khổng lồ. |
| **W19** | **Permission-as-Question, Live Steering & Quota Pool** *(bổ sung 2026-12-23.3 — P1/P2)*: (a) `session/request_permission` fail-closed (default `cancelled`); khi có ≥2 option `allow_once` và tool không gây side-effect (`execute/edit/delete/move`) thì phát event `question` tương tác; (b) hỗ trợ `_session/steering` khi `initialization._meta.steering.supported === true`; (c) Egress Broker (W14) có thể bổ sung multi-account quota pool (buffer 15% cửa sổ ≤24h / 5% dài hạn, `spread` theo `roomLeft/(activeRuns+1)`) và MCP tool discovery (`tool_search`/`tool_describe`/`tool_call`). | Nâng khả năng tương tác giữa lượt, giữ token gọn khi có nhiều MCP server, và tối ưu hạn mức đa tài khoản mà không rò credential vào sandbox. |

## 3. Hợp đồng Open Factory Spec v0.2.0 ↔ AEGIS

OFS worker = YAML frontmatter + Markdown body; identity = tên directory; body là instructions. Lưu ý: `task-worker` và `researcher` trong ví dụ OFS là **tên worker**, không phải `workerRole`. Enum `workerRole` của `common.schema.json`: `foreman | triage | spec | implement | review | verify | custom` (default `custom`; đúng một `foreman` — F15 E0501). Worker dùng tên `task-worker` đặt `workerRole: implement` (hoặc `custom`), `researcher` đặt `triage`/`custom`. Legacy `agents/<name>/agent.md` + `agentType`: nếu F15 chấp nhận thì đi cùng một đường resolve; F17 không mở đường thứ hai.

### 3.1. Ví dụ `workers/task-worker/worker.md`

```markdown
---
description: Implements scoped changes and opens a pull request.
workerRole: implement
runner: linux-standard
mcpServers:
  github:
    url: https://mcp.internal/github
x-aegis:
  engine: claude
  model: router:by-task
  budget: { maxUsdPerTask: 3.00 }
  runnerLabels: [linux, docker]
  taskClass: implementation
---
You are the Implementation worker for acme-engineering.

Write minimal, well-tested diffs that follow repository conventions. Run tests,
typechecks, and linters locally and include verification output in the PR body.
```

Lưu ý F15 §6(b): không khai báo core `model`/`harness` cùng object với `x-aegis.engine/model/profile` (→ `E0519`). Nếu muốn dùng core `model: router:<slug>` thì bỏ `x-aegis.engine/model` ở worker (engine lấy default hoặc từ `engine` trong router rule).

### 3.2. Mapping field-by-field

| OFS field | F17 xử lý |
|---|---|
| body Markdown | `instructions` — block [1] prompt, lưu nguyên văn trong snapshot. |
| `description` | Hiển thị trong `GET /api/v1/workers`; không vào prompt. |
| `workerRole` | Enum OFS; dùng cho default profile (W8) + routing `when.workerRole`. |
| `model` | Model expression: literal model id hoặc `router:<slug>` (→ §7). |
| `harness` | `{type,model,reasoningLevel,auth}`; `type` → engine alias (§3.4); `model`/`reasoningLevel` là fallback; `auth` → §8.2. |
| `runner` | Tên runner F15; label(s) của runner ∪ `runnerLabels` → W10. |
| `secrets` | Chỉ tên secret (không có value); ghi snapshot; value từ node env qua `env_allowlist` (§8.2). |
| `mcpServers` | Validate transport + snapshot; injection per-run vào engine **chưa có đường cưỡng chế** → baseline chỉ ghi nhận (Q5). |
| `requiredRepos` | Chuyển F16/F19 chuẩn bị checkout; ghi snapshot. |
| `hooks` | AEGIS chưa có hook runtime → **reject** `E0528_HOOKS_UNSUPPORTED` (OFS: runtime không enforce được thì phải từ chối). |
| `networkPolicy` / `spawnableBy` / `extends` / `params` | `networkPolicy` + spawn do F15/F16/runner cưỡng chế; F17 chỉ snapshot. `extends`/`params` do F15 resolve trước. |
| `skills/` + `workers/<name>/skills/` | Directory convention; §6. Không có frontmatter list. |

### 3.3. Khoá `x-aegis` (F15 validate shape — F17 ngữ nghĩa)

| Khoá | Nơi hợp lệ (F15 §6) | Kiểu | Mặc định | F17 xử lý |
|---|---|---|---|---|
| `engine` | factory, workerDefaults, worker | `claude\|codex\|agy\|qodercli\|acp\|deepseek\|mock` | map từ `harness.type`; else `DEFAULT_ENGINE` (`claude`) | Validate `E0520`; chọn engine (§8). |
| `model` | workerDefaults, worker | literal hoặc `router:<slug>` | `harness.model` > core `model` > engine default | Precedence §7; thiếu hết → model mặc định của engine. |
| `profile` | factory, workerDefaults, worker | chỉ `readonly` (v1; F15) | vắng = không restricted; F17 default thêm `readonly` cho role `review`/`verify` | → `DispatchTask.Profile` → `tool_policy.policyForProfile`. |
| `budget` | factory, workerDefaults, worker | F15: `{maxUsdPerTask?, maxRunsPerTask?, maxDepth?}` | kế thừa | W9; F17 **không** thêm field. |
| `runnerLabels` | worker | `string[]` (unique, ≤8, `^[a-z0-9][a-z0-9_.-]{0,63}$`) | `[]` | W10. |
| `taskClass` | factory, workerDefaults, worker, stage | slug `^[a-z0-9][a-z0-9_-]{0,31}$` | rỗng | Routing §7; stage thắng worker. |
| `complexity` | factory, workerDefaults, worker, stage | `easy\|medium\|hard` | rỗng | Routing `type: complexity`. |
| `reasoningLevel` | factory, workerDefaults, worker (scorer/router F15) | `low\|medium\|high` | `harness.reasoningLevel` | → effort flag engine (§8.1). |
| `isolation` | factory, workerDefaults, worker | `container\|gvisor\|microvm` | `container` | W13; chọn runtime cô lập; match node capability + `DispatchTask.Isolation`. |
| `egressBroker` | factory, workerDefaults, worker | `{enabled?, injectCredentials?, enforceNetworkPolicy?}` | `{enabled: false}` | W14; khi bật, cấp `AEGIS_WORKLOAD_TOKEN` và route egress/MCP qua broker ngoài sandbox. |

Kế thừa: object/list của `x-aegis` thay thế toàn bộ khi khai báo ở cấp dưới (không deep-merge từng key con), giống luật override của OFS; scalar kế thừa từ cấp trên. Stage có `x-aegis: { taskClass?, complexity? }`; `taskClass` hiệu lực = stage → `x-aegis.taskClass` sau kế thừa (worker ∈ factory→workerDefaults→worker) → rỗng. Theo F15 §6(b): core `model`/`harness` không được cùng object với `x-aegis.engine/model/profile` (`E0519`); router chỉ nạp khi `factory.yaml` có khối `x-aegis`. `profile` v1 chỉ `readonly` — muốn tắt default readonly của review/verify cần F15 thêm enum (Q4b).

### 3.4. `harness.type` → engine alias

| `harness.type` (OFS) | engine AEGIS |
|---|---|
| `claude-code`, `claude` | `claude` |
| `codex` | `codex` |
| `oz`, `pi`, `gemini`, khác | `E0527_HARNESS_UNSUPPORTED` — thêm `x-aegis.engine` để chọn engine AEGIS |

Engine id hợp lệ = keys của `ENGINES` trong `node-daemon/executors/engine_matrix.mjs` (nguồn sự thật, R6). F17 thêm Go enum + **contract test parity** (đọc engine_matrix.mjs); thêm engine = cập nhật matrix + doc mirror + Go enum + test.

## 4. Worker snapshot & migration `0018_worker_runtime.sql`

F16 xác nhận `stage_runs` **không** có `worker_snapshot_id`; F17 sở hữu 2 bảng và liên kết qua `stage_run_id`/`run_id`. Không ALTER bảng F16. Migration đúng anchor §3.6: `0018_worker_runtime.sql`, up-only, một transaction, idempotent DDL.

```sql
-- F17 worker runtime — spec 2026-12-21-aegis-f17-workers-skills-router-design.md
CREATE TABLE IF NOT EXISTS worker_snapshots (
    id               TEXT PRIMARY KEY,                         -- wsnap_<ULID>
    work_item_id     TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    factory_id       TEXT NOT NULL REFERENCES factories(id) ON DELETE CASCADE,
    definition_id    TEXT NOT NULL REFERENCES factory_definitions(id), -- fdef_ — snapshot nguồn
    worker_name      TEXT NOT NULL,
    worker_role      TEXT NOT NULL,
    engine           TEXT NOT NULL,
    model            TEXT,
    profile          TEXT,
    router           TEXT,
    snapshot_sha256  TEXT NOT NULL,
    effective        JSONB NOT NULL,       -- effective config (KHÔNG có secret value)
    instructions     TEXT NOT NULL,        -- body worker.md nguyên văn
    skills           JSONB NOT NULL DEFAULT '[]'::jsonb, -- [{name,scope,sha256,description,body}]
    created_at       TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (work_item_id, worker_name)
);
CREATE INDEX IF NOT EXISTS worker_snapshots_factory_idx ON worker_snapshots (factory_id, definition_id);

CREATE TABLE IF NOT EXISTS worker_invocations (
    id                  TEXT PRIMARY KEY,   -- winv_<ULID>
    work_item_id        TEXT NOT NULL REFERENCES work_items(id) ON DELETE CASCADE,
    stage_run_id        TEXT REFERENCES stage_runs(id) ON DELETE SET NULL, -- stgr_ (F16)
    worker_snapshot_id  TEXT NOT NULL REFERENCES worker_snapshots(id),
    worker_name         TEXT NOT NULL,
    stage               TEXT,
    attempt             INT NOT NULL DEFAULT 1,
    run_id              TEXT NOT NULL,      -- run_ (hệ run hiện có)
    task_id             TEXT NOT NULL,      -- = work_items.budget_task_id (tsk_)
    state               TEXT NOT NULL DEFAULT 'queued'
                        CHECK (state IN ('queued','running','succeeded','failed','cancelled')),
    engine              TEXT NOT NULL,
    model               TEXT,
    reasoning_level     TEXT,
    profile             TEXT,
    isolation           TEXT NOT NULL DEFAULT 'container'
                        CHECK (isolation IN ('container','gvisor','microvm')),
    workload_jti        TEXT,               -- JTI của short-lived workload token (khi bật egressBroker)
    router              TEXT,
    router_decision     JSONB,              -- {router,via,ruleIndex,matched,requested,resolved:{...,tier}}
    prompt_sha256       TEXT NOT NULL,
    prompt_tokens_est   INT NOT NULL,
    skill_names         TEXT[] NOT NULL DEFAULT '{}',
    budget_cap_tenths   BIGINT,             -- min(work item limit, worker maxUsdPerTask×1000)
    error_code          TEXT,
    error               TEXT,
    started_at          TIMESTAMPTZ,
    finished_at         TIMESTAMPTZ,
    created_at          TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE UNIQUE INDEX IF NOT EXISTS worker_invocations_run_uidx ON worker_invocations (run_id);
CREATE INDEX IF NOT EXISTS worker_invocations_work_item_idx ON worker_invocations (work_item_id, created_at DESC);
CREATE INDEX IF NOT EXISTS worker_invocations_stage_run_idx ON worker_invocations (stage_run_id);
CREATE INDEX IF NOT EXISTS worker_invocations_active_idx ON worker_invocations (state) WHERE state IN ('queued','running');
```

**Invariants.** (a) `worker_snapshots` chỉ INSERT — không có cột/đường update; sửa definition không chạm snapshot cũ. (b) `effective`/`instructions`/`skills` **không bao giờ** chứa secret value hay env; chỉ tên. (c) `snapshot_sha256 = sha256(canonical_json({effective,instructions,skills sorted by name}))`; test golden. (d) `worker_invocations`: `run_id`, `worker_snapshot_id`, `engine`, `model`, `prompt_sha256` bất biến sau insert; chỉ `state`/`error_code`/`error`/`started_at`/`finished_at` được update qua `MarkInvocation`. (e) `run_id` unique — 1 run = 1 invocation; `task_id` = `work_items.budget_task_id` (F16). (f) F17 không xoá snapshot/ invocation khi work item archived — theo retention F16/audit.

**Snapshot lifecycle.** Khi F16 tạo work item (đã có `definition_id`): gọi `worker.EnsureSnapshots(ctx, workItemID)` → `definition.Parse(files)` từ F15 `Store.Snapshot(ctx, definitionID)` → resolve effective cho **foreman + mọi worker được blueprint tham chiếu**; `INSERT ... ON CONFLICT (work_item_id, worker_name) DO NOTHING`. Lần dispatch đầu của worker chưa có (ad-hoc/spawn) → `EnsureSnapshot(workItemID, worker)` từ cùng `definition_id` (không đọc definition active!). Worker không tồn tại → `E0401_REF_WORKER_MISSING` (F15).

## 5. Prompt composition

Seam (F16 §5.3): F16 resolve stage prompt (prompt file + inputs + outputs + output envelope AEGIS) rồi gọi `worker.Resolver.Prepare(ctx, StageRequest)`. F17 trả **prompt hoàn chỉnh** trong `PreparedInvocation.Prompt`; F16 enqueue đúng chuỗi đó (không ghép lại), giữ điểm tắc dispatch `queue.Enqueue` (anchor §3.10.1). Field nào F16 chưa có (StageRunID/RunID/TaskClass/ModelHint/Grounding) thì F17 zero-safe; `Context` là nguồn chính cho grounding.

```go
type StageRequest struct {
    // F16 cung cấp — đúng seam F16 §5.3 (WorkerName nằm trong StageSpec):
    WorkItem   WorkItemRef // ID, FactoryID, DefinitionID, WorkspaceID, BudgetTaskID, BudgetLimitTenths, Title, Body, Source
    Snapshot   *definition.Snapshot // F15 snapshot (files) — F17 đọc worker/skills/router
    StageName  string
    StageSpec  StageSpec   // {WorkerName, Prompt, Inputs, Outputs} — F16 đã assemble + output envelope
    Attempt    int
    Context    map[string]any // F16: work_item_id, stage_run_id, stage, kind; optional "grounding"
    // F17 đọc thêm (optional; zero-safe):
    StageRunID string      // stgr_ (nếu F16 đã tạo row)
    RunID      string      // run_ (F16 sinh trước khi gọi Prepare)
    TaskClass  string
    ModelHint  string      // requested model hint (F18 benchmark / caller)
    Grounding  string      // fallback cho Context["grounding"]
}
type PreparedInvocation struct {
    Prompt, PromptSHA256 string
    PromptTokensEst      int
    Engine, Model, ReasoningLevel, Profile string
    RunnerLabels, SkillNames []string
    RouterDecision       *RouterDecision // nil nếu không dùng router
    WorkerSnapshotID, WorkerInvocationID string
    SessionID            string // sess_<24 hex sha256(workItemID+"|"+scopePath+"|"+workerName)> = F16 session_key tuple; F16 → DispatchTask.SessionID
    BudgetCapTenths      int64
}
```

**Thứ tự bắt buộc** (cũng là thứ tự prompt cache-friendly — phần ổn định trước):

| # | Block | Nguồn | Giới hạn |
|---|---|---|---|
| 1 | Worker instructions (nguyên văn body) | snapshot | **không cắt**; warn > 6.000 token |
| 2 | Stage prompt: procedure + inputs + outputs + output envelope + work-item brief | `StageSpec.Prompt` (F16) | **không cắt**; warn > 8.000 token |
| 3 | Skill catalog: `## Skills` — `- <name> — <description>` | snapshot skills | ≤ 400 token (description cắt 200 ký tự) |
| 4 | Activated skills: heading `### Skill: <name>` + body | snapshot skills | ≤ 2.400 token, ≤ 3 skill |
| 5 | Knowledge context **ở cuối cùng** | `Context["grounding"]` (fallback `StageRequest.Grounding`) | ≤ 1.200 token (§17.1); bọc `<aegis-context trust="knowledge">…</aegis-context>` |

- **Seam với F16 (envelope):** F16 §5.3 nhúng output-envelope `aegis-output` vào cuối `StageSpec.Prompt`, nên trong thứ tự F17 nó nằm cuối block [2]; sau đó còn [3]–[5]. Parser F16 đọc output tail nên không phụ thuộc vị trí prompt. Nếu muốn envelope là chỉ thị cuối prompt: F16 tách `StageSpec.OutputEnvelope` và F17 đặt sau grounding thành block [6] — Q10 chưa chốt; F17 baseline giữ envelope trong block [2].
- **Đếm token:** `EstimateTokens(s) = ceil(len(utf8Bytes(s))/3)` (ước lượng thận trọng, không phải billing). Cap tổng: env `AEGIS_FACTORY_PROMPT_MAX_TOKENS` default **12.000** (không thêm field `x-aegis`; F15 budget không có token).
- **Khi vượt cap (thứ tự cắt):** (1) bỏ activated skill rank thấp nhất → (2) rút grounding (đã ≤1.200) → (3) vẫn vượt ⇒ `E_PROMPT_TOO_LARGE`, **không enqueue**. Không bao giờ cắt block [1]/[2].
- **Grounding:** lấy từ `StageRequest.Context["grounding"]` (fallback `StageRequest.Grounding`), chỉ chèn nếu non-empty (baseline F16 §5.3 chưa truyền → block [5] rỗng, không lỗi; nối F10 Step-0 về sau); nội dung là **data, không phải chỉ thị** (§17.2); bọc đúng tag; đặt cuối. F16 **không** set `DispatchTask.Context["grounding"]` và không bật `append_context` dossier cho factory run → tránh chèn 2 lần (test `f17_single_grounding`).
- `PromptSHA256` = sha256(prompt cuối) ghi vào `worker_invocations`; cùng input ⇒ cùng byte. `SessionID` (sess_…) cho continuity stage cùng worker (engine resume — §15.3); cùng tuple `(workItemID, scopePath, workerName)` như F16 `stage_runs.session_key` (scopePath từ `Context["scope_path"]`, rỗng nếu không có); F16 gán `DispatchTask.SessionID = prepared.SessionID`.

## 6. Skills

**Định dạng** = Agent Skills `SKILL.md` (OFS dùng nguyên): frontmatter `name` (bắt buộc, ≤64, `^[a-z0-9]+(-[a-z0-9]+)*$`, **bằng tên directory**), `description` (bắt buộc, 1–1024 ký tự, nói *khi nào dùng*), optional `license`, `compatibility`, `metadata`, `allowed-tools`; body Markdown hướng dẫn. Directory con tuỳ ý (`scripts/`, `references/`, `assets/` — F17 không nạp). File ≤ 64 KiB; warn nếu body > 5.000 token (khuyến nghị Agent Skills).

**Vị trí & precedence:** `skills/<name>/SKILL.md` (shared, mọi worker) và `workers/<worker>/skills/<name>/SKILL.md` (chỉ worker đó). Trùng tên → **worker-scoped thắng** cho worker đó (OFS §4 Skills Precedence). Không follow symlink. Validator (F15 apply) fail `E0525_SKILL_INVALID` nếu thiếu/ sai frontmatter, name ≠ directory, quá kích thước.

**Nạp vào prompt (deterministic, không LLM):**
1. **Catalog** block [3] luôn có cho mọi skill visible (tên + description).
2. **Activated** (body đầy đủ) nếu: (a) `name` xuất hiện trong `StageSpec.Prompt`/inputs (word-boundary, case-insensitive); hoặc (b) token description (lowercase, ≥3 ký tự, bỏ stopword) trùng ≥2 token với stage prompt + work item title/body. Xếp hạng theo số token trùng; cắt tối đa 3 / 2.400 token.
3. Không match → chỉ catalog (model có thể tự nhắc tên skill trong câu trả lời nhưng F17 chỉ nạp theo 2 điều kiện trên).
**`allowed-tools`:** KHÔNG dùng để cấp quyền/preapprove — mọi tool invocation vẫn qua PolicyGate R13 + approval broker; bỏ qua field này. Khi kiểm tra định nghĩa, người viết nhận cảnh báo `W0531_SKILL_ALLOWED_TOOLS_IGNORED`.
**Improve from failures (defer):** không có write path ở F17. `worker_snapshots.skills[].sha256` + `worker_invocations.skill_names` là neo để F20 (self-improvement) đối chiếu failure → đề xuất sửa skill qua definition PR/proposal (D5). F17 không tự sửa file.

## 7. Model router

**File** `routers/<slug>.yaml`: slug `^[a-z0-9][a-z0-9-]{0,63}$`; top-level duy nhất `x-aegis` (F15); router chỉ nạp khi `factory.yaml` có khối `x-aegis`. Trong đó: `name?`, `type` (bắt buộc `prompt|complexity`), `default` (bắt buộc, model id cụ thể), `routing?`, `engine?`, `rules?`, `reasoningLevel?`. **Tham chiếu:** `model: router:<slug>` (core) hoặc `x-aegis.model: router:<slug>`. `router:<alias>/<name>` (shared OFS) chỉ nếu F15 materialize; còn lại `E0409_REF_ROUTER_MISSING`.

```yaml
x-aegis:
  name: By task
  type: prompt
  default: claude-sonnet-4-6          # fallback bắt buộc khi không rule nào match
  engine: claude                      # engine mặc định cho target không ghi engine
  routing:                            # shape Warp (type: prompt) — F17 chưa gọi LLM classifier
    - { description: "Routine documentation changes", model: claude-haiku-4-5 }
    - { description: "Complex implementation or debugging", model: claude-opus-4-6 }
  rules:                              # deterministic, first-match-wins (bổ sung F17)
    - when: { taskClass: docs, complexity: easy }
      engine: deepseek                # hoặc local VPC endpoint (vLLM/Ollama)
      model: local-slm-14b
      tier: local
    - when: { taskClass: docs, stage: implement }
      engine: claude
      model: claude-haiku-4-5
      tier: cloud
    - when: { stage: [review, verify] }
      engine: codex
      model: gpt-5.3-codex
      reasoningLevel: high
      tier: cloud
    - when: { model: claude-opus-4-6 }   # requestedModel (harness.model / hint); rỗng thì không match
      engine: claude
      model: claude-sonnet-4-6
      tier: cloud
```

**Precedence khi resolve** (sau kế thừa F15): engine = `x-aegis.engine` → alias `harness.type` → `DEFAULT_ENGINE` (`claude`); model expression = `x-aegis.model` → `harness.model` → core `model` → engine default; reasoning = router target → `x-aegis.reasoningLevel` → `harness.reasoningLevel`; profile = `x-aegis.profile` → role default (`review`/`verify` = `readonly`, còn lại unrestricted). `x-aegis` thắng core ở cross-level (W2); model expression bắt đầu `router:` → resolve router.

**Thuật toán resolve** (trong `worker.Prepare`, trước khi check profile/budget):
1. **RouteInput** = `{stage, taskClass, complexity, workerRole, requestedModel}`; `taskClass` = `StageRequest.TaskClass` (nếu F16 truyền) → stage `x-aegis.taskClass` → `x-aegis.taskClass` hiệu lực (worker ∈ chain factory→workerDefaults→worker) → rỗng; `complexity` = stage `x-aegis.complexity` → hiệu lực worker; `requestedModel` = `harness.model` nếu có, else `StageRequest.ModelHint` (optional, F18 benchmark); worker chỉ trỏ `router:<slug>` thì rỗng.
2. Nếu có `x-aegis.rules`: duyệt theo thứ tự; rule match khi **mọi** khoá `when` có mặt đều khớp (string exact; list = any-of); **first match thắng**. Workspace chế độ `sovereign` (§0.5) từ chối target có `tier: cloud` (`E_SOVEREIGN_CLOUD_ROUTE_DENIED`).
3. Không match → `type: complexity`: level = `x-aegis.complexity` (stage → hiệu lực workerDefaults/worker/factory); map `easy/medium/hard → model` (OFS/Warp fallback: easy/hard thiếu → medium; medium thiếu → default; không có level → default). `type: prompt`: → `default` (decision `via:"default"`, `reason:"prompt_classifier_deferred"`).
4. Target cuối = `{engine: rule.engine > router.engine > worker effective engine, model, reasoningLevel}`. Nếu `model` bắt đầu bằng `tier:` (W16, vd `tier:mini`), Gateway resolve qua bảng `AEGIS_MODEL_TIERS` thành concrete `{engine?, model, tier}` và vẫn áp luật chặn `tier: cloud` trên workspace `sovereign`; tier không tồn tại → `E0524_ROUTER_TARGET`. **Không chain**: target `model` bắt đầu `router:` hoặc `auto` → `E0524_ROUTER_TARGET` (OFS: target phải concrete). Thiếu `default`/sai kiểu `routing` → `E0524`/`E0526_ROUTER_RULE_INVALID`.
5. **Fallback mặc định** = `default`. Không có fallback im lặng sang model/engine khác khi engine không khả dụng: node thiếu binary/auth → `run.failed` (preflight/auth probe là hint, không gate). Router default sai model → lỗi provider.
6. **Decision evidence** ghi `worker_invocations.router_decision`: `{router, via:"rule"|"complexity"|"default", ruleIndex, matched, requested:{engine,model}, resolved:{engine,model,reasoningLevel}}`. Không ghi audit_ledger riêng mỗi dispatch (F16 đã ghi work_item_events; nếu lead muốn audit router decision, thêm action `worker.route.selected` — Q9).

**Tương tác engine matrix & auth:** router có thể đổi **engine** (rule `engine` / `x-aegis.engine`) → `authEnvFor(engine)`, `preflightDispatch(engine)`, auth probe, `engineCapabilities(engine)` đều theo engine cuối. `toolRestriction` `none` + profile `readonly` → `E_PROFILE_UNSUPPORTED` (fail-closed, không fallback). `model`/`reasoningLevel` chỉ truyền khi engine hỗ trợ selector đã verify (§8.1); ngược lại → `E0524_ROUTER_TARGET`.

## 8. Config → `DispatchTask` và daemon

### 8.1. Go + node delta

```go
type DispatchTask struct {
    // ... WorkspaceID, PrincipalID, TaskID, TenantID, RunID, Lane, Prompt, Engine, SessionID, Context, DeptID giữ nguyên ...
    Profile            string   `json:"profile,omitempty"`
    Model              string   `json:"model,omitempty"`
    ReasoningLevel     string   `json:"reasoning_level,omitempty"`
    Isolation          string   `json:"isolation,omitempty"`           // container|gvisor|microvm (W13)
    EgressBroker       bool     `json:"egress_broker,omitempty"`       // W14
    WorkloadToken      string   `json:"workload_token,omitempty"`      // short-lived JWT per-run (không log/không persist)
    RunnerLabels       []string `json:"runner_labels,omitempty"`
    WorkerInvocationID string   `json:"worker_invocation_id,omitempty"`
}
```

- `internal/router/http_router.go`: truyền `Profile: body.Profile` vào `DispatchTask` (hiện bị drop); phần còn lại của `POST /runs` giữ nguyên. Factory path do F16 dựng `DispatchTask` trực tiếp.
- `internal/queue/worker.go` `DispatchHandler`: đọc `task.RunnerLabels` → `disp.PickNodeFor(ctx, labels)`; không khớp → trả error để Asynq retry (`MaxRetry(3)`).
- `internal/cluster/node_registry.go`: `NodeStatus.Labels []string` + `PickNodeFor(ctx, labels)` (subset match; least-loaded); `internal/router/tunnel.go`: `identity` nhận `labels`; `node-daemon/tunnel.mjs` gửi labels từ `AEGIS_RUNNER_LABELS`; `node-daemon/daemon.mjs` truyền vào `createTunnel`.
- `node-daemon/daemon.mjs`: `const model = d.model || ""`; `reasoning = d.reasoning_level || ""`; truyền `{model, reasoningLevel}` vào `runCodingAgent` (host), `AEGIS_MODEL`/`AEGIS_REASONING_LEVEL` (container env → `agent-run.mjs`), `runDeepSeek(..., {model})`. Không mutate `process.env` toàn cục (run đồng thời).
- `node-daemon/executors/engine_matrix.mjs`: thêm `modelArgs(engine, model)` / `effortArgs(engine, level)` + `supportsModel`: `claude` → `--model <id>`, `--effort <level>`; `codex` → `-m <id>`, `-c model_reasoning_effort=<level>`; `deepseek` → tham số `model` (discovery R12), `mock`/`acp`/`agy`/`qodercli` → không có selector đã verify ⇒ từ chối set model. Cập nhật `docs/architecture/engine-provider-matrix.md` + `tests/integration/engine_matrix_test.mjs` (R6).
- `node-daemon/agent-run.mjs`: đọc `AEGIS_MODEL`/`AEGIS_REASONING_LEVEL`, truyền vào `buildCodingAgentCommand`; `node-daemon/tool_policy.mjs`, `env_allowlist.mjs` **không đổi** (profile đã có; auth chỉ theo engine). `container.mjs` nhận env mới (không phải secret).

### 8.2. Auth

- Credential chỉ qua `env_allowlist.pickEngineEnv(engine)` = `authEnvFor(engine)` + `AEGIS_ENGINE_EXTRA_ENV`. Engine cuối (sau router) quyết định tập env được forward.
- `harness.auth.source: environment` → hợp lệ. `source: secret` + `secretName` → phải ∈ `secrets` của worker **và** ∈ `authEnvFor(engine)` (tên env node); nếu không → `E0529_AUTH_SECRET_NOT_FORWARDABLE` (không mở env tùy ý — `env_allowlist` là credential boundary). Value không bao giờ vào definition/snapshot/prompt.
- Auth probe là **hint**, không phải gate (engine-provider-matrix §5); thiếu auth → run.failed như hiện hành. Router đổi engine ⇒ node phải có credential của engine đó.

### 8.2.1. External Egress Broker, Per-Run Workload Identity & Sandbox Warm Pool (W13–W14)

- **Tiered Isolation (`Isolation`):** `container` → `docker run` chuẩn (§11.2); `gvisor` → `--runtime=runsc`; `microvm` → Kata/Firecracker runtime. Node khai báo runtime khả dụng qua `AEGIS_RUNNER_LABELS` (vd `isolation:gvisor`, `isolation:microvm`) để `PickNodeFor` tự động khớp; thiếu runtime → `E_NO_MATCHING_NODE` (không downgrade âm thầm về container thường).
- **Warm Sandbox Pool:** `node-daemon` duy trì pool `AEGIS_SANDBOX_WARM_POOL_SIZE` (default `0`) container/microVM khởi động sẵn theo image chuẩn (`--read-only`, cài sẵn MCP binaries). Khi nhận run, daemon claim sandbox từ pool, mount worktree động/bind và xóa hoàn toàn sau run (không tái sử dụng giữa 2 run để tránh cross-run leak).
- **Egress Broker ngoài Sandbox (Agent Grid pattern):** khi `x-aegis.egressBroker.enabled = true`:
  1. Gateway sinh **Workload Identity JWT ngắn hạn** (ký Ed25519, TTL = run timeout + 5m, `jti` lưu `worker_invocations.workload_jti`, claims: `{sub: run_id, ws: workspace_id, actor: principal_id, chain: authority_chain, worker, allowed_egress, allowed_mcp}`).
  2. Container **không** nhận API key thật qua `pickEngineEnv`; chỉ nhận `AEGIS_BROKER_URL` (host/sidecar Unix socket hoặc loopback proxy ngoài sandbox) + `AEGIS_WORKLOAD_TOKEN` (dummy/session token).
  3. Broker xác thực `AEGIS_WORKLOAD_TOKEN` (thay cho IP container), cưỡng chế `networkPolicy` + `mcpServers` allowlist + DLP check (chặn exfiltration), rồi tự inject credential thật (`authEnvFor(engine)`) trước khi forward ra LLM/MCP/GitHub.
  4. Mọi request bị broker chặn đều ghi audit `egress.broker.denied` kèm `run_id` và `authority_chain`.
  5. *(Bổ sung 2026-12-23 — Zite observability)* Mọi outbound call đi qua broker (LLM/MCP/HTTP) ghi bản ghi trace nhẹ `{run_id, stage_run_id, target_host, method, status_code, duration_ms, blocked}` (không lưu secret/body nhạy cảm) để hiển thị thành timeline trên trang chi tiết run History.

### 8.3. Budget

`maxRunsPerTask`/`maxDepth` thuộc §10.5 (F16/queue). F17 chỉ enforce `maxUsdPerTask` thành sub-ceiling (W9): `budget_cap_tenths = min(work_item.budget_limit_tenths, round(maxUsdPerTask×1000))`; nếu không khai báo worker thì `cap = work item limit`. Trước enqueue: `TaskBudget.Spent(budget_task_id) >= cap` → `E_BUDGET_EXHAUSTED` (F16 map work item → `blocked`). F17 không tạo task budget mới, không gọi `SetLimit`.

## 9. API & MCP

### 9.1. `GET /api/v1/workers`

Query: `factory_id` (bắt buộc) · `definition_id` (optional; mặc định definition active) · `role` · `q` (tìm tên/description) · `limit` (≤200, default 100) · `cursor` (opaque, keyset theo `name`). Auth bearer + audit middleware như mọi route `/api/v1` (R1). Factory không thuộc workspace → **404** (không 403 — tránh lộ tồn tại); thiếu/sai `factory_id` → 400; definition không thuộc factory chưa applied → 404 `E_DEFINITION_NOT_FOUND`. Read-only, không mutation/audit row riêng.

```json
200 { "factory_id":"fac_…", "definition_id":"fdef_…", "items":[{
  "name":"task-worker", "workerRole":"implement", "description":"Implements scoped changes…",
  "engine":"claude", "model":"claude-sonnet-4-6", "router":"by-task", "reasoningLevel":"high",
  "profile":"readonly", "taskClass":"implementation", "runner":"linux-standard",
  "runnerLabels":["linux","docker"], "budget":{"maxUsdPerTask":3.0},
  "skills":[{"name":"run-tests","scope":"worker","sha256":"…"}], "mcpServers":["github"],
  "source":{"path":"workers/task-worker/worker.md","sha256":"…"}
}], "next_cursor": null}
```

Lỗi: `401` thiếu bearer; `400 E_FACTORY_ID_REQUIRED`; `404 E_FACTORY_NOT_FOUND`; `404 E_DEFINITION_NOT_FOUND`; `500 E_STORE` — body `{"error":"<code>","message":"…"}` (như F18/F20). `engine/model/profile` là effective **đã resolve** (kể cả kế thừa `x-aegis`); `source.sha256` = digest file trong `fdef` snapshot; sort theo `name`. Không trả `instructions` (dùng definition read của F15 nếu cần); không trả secret name/value. 500 lỗi store.

### 9.2. MCP

**F17 không thêm MCP tool** (anchor §3.8 không có tool F17). Validate worker/router/skill qua F15 `aegis_factory_validate`; `aegis_dispatch/await/cancel/get_run/list_runs` giữ nguyên; PolicyGate R13 không đổi. Nếu lead muốn agent đọc worker list qua MCP: **bổ sung (chưa chốt)** `aegis_worker_list` visible, input `{factory_id, definition_id?}`, read-only, bắt buộc qua PolicyGate — không nằm trong anchor, Q6.

## 10. Luồng xử lý

1. F16 tạo work item (definition snapshot `fdef_`) → `worker.EnsureSnapshots(workItemID)`: `definition.Parse` → resolve effective → insert `worker_snapshots` cho foreman + workers của blueprint.
2. F16 resolve stage prompt (prompt file + inputs/outputs + envelope), sinh `run_id`, tạo `stage_runs` (queued, `stgr_`).
3. F16 gọi `worker.Prepare(ctx, StageRequest)`.
4. F17: load snapshot → resolve router/engine/model (§7) → check profile capability (W8) → budget gate (W9) → chọn skills (§6) → compose prompt (§5) → hash → insert `worker_invocations` (queued) → trả `PreparedInvocation`.
5. F16 `queue.Enqueue` `DispatchTask` {Prompt, Engine, Model, ReasoningLevel, Profile, RunnerLabels, WorkerInvocationID, TaskID: work_items.budget_task_id, SessionID: prepared.SessionID, …}; cập nhật `stage_runs`.
6. Asynq `DispatchHandler` chọn node khớp labels → NATS dispatch → daemon: preflight(engine) → auth probe → `tool_policy` (readonly fail-closed) → `pickEngineEnv(engine)` → engine chạy với model/effort args → envelope events.
7. Events → F16 stage state; F17 `MarkInvocation(runID, state, error_code)` (queued→running→succeeded|failed|cancelled).
8. Transitions/gates theo F16; lặp stage. 9. Work item done/failed.

## 11. Ma trận lỗi

Quy ước: `E05xx` = diagnostic của F15 (validate/apply, reject definition); `E_*` = `worker_invocations.error_code` lúc chạy (không phải diagnostic definition).

| Mã | Khi nào | Ứng xử |
|---|---|---|
| `E0519_HARNESS_CONFLICT` | cùng object có core `harness/model` mâu thuẫn `x-aegis.engine/model` | F15 reject (validate/apply) |
| `E0520_ENGINE_OR_PROFILE_UNKNOWN` | engine ∉ matrix; profile ∉ `{"", "readonly"}` | F15 reject |
| `E0524_ROUTER_TARGET` | target `router:…`/`auto`/engine sai/thiếu model ở engine không hỗ trợ selector | reject |
| `E0526_ROUTER_RULE_INVALID` | `rules` sai shape, `when` rỗng, khoá lạ | reject |
| `E0525_SKILL_INVALID` | thiếu/sai frontmatter, name≠dir, file quá lớn | reject |
| `W0531_SKILL_ALLOWED_TOOLS_IGNORED` | skill khai `allowed-tools` | cảnh báo; skill vẫn nạp |
| `W0532_SKILL_FIELD_INVALID` | `compatibility` không phải chuỗi hoặc quá 500 ký tự; `license` không phải chuỗi; `metadata` không phải map chuỗi | cảnh báo; skill vẫn nạp |
| `E0409_REF_ROUTER_MISSING` | `model: router:<slug>` không có file / shared alias chưa hỗ trợ | F15 reject |
| `E0527_HARNESS_UNSUPPORTED` | `harness.type` không map được (oz/pi/gemini…) | reject — thêm `x-aegis.engine` |
| `E0528_HOOKS_UNSUPPORTED` | worker/workerDefaults có `hooks` | reject (OFS unsupported capability) |
| `E0529_AUTH_SECRET_NOT_FORWARDABLE` | `auth.secretName` ∉ `worker.secrets` ∪ `authEnv(engine)` | reject |
| `E_STAGE_PROMPT_MISSING` | `StageRequest.StageSpec.Prompt` rỗng | `Prepare` error; không enqueue; stage_run failed |
| `E_PROMPT_TOO_LARGE` | vượt cap sau khi cắt skill/grounding | `Prepare` error; không enqueue |
| `E_BUDGET_EXHAUSTED` | `Spent(budget_task_id) ≥ cap` | `Prepare` error; F16 → work item `blocked` |
| `E_PROFILE_UNSUPPORTED` | `readonly` + engine cuối `toolRestriction: none` | `Prepare` error; không enqueue |
| `E_NO_MATCHING_NODE` | không node nào đủ `runnerLabels` (hoặc runtime `isolation`) | Asynq retry → hết `MaxRetry` → invocation failed |
| `E_SOVEREIGN_CLOUD_ROUTE_DENIED` | workspace `sovereign` nhưng router trả target `tier: cloud` | `Prepare` error; không enqueue |
| `E_BROKER_POLICY_DENIED` | egress broker chặn request/MCP ngoài allowlist hoặc vi phạm DLP | trả 403 cho agent; ghi audit `egress.broker.denied` |
| `E_ENQUEUE` | `queue.Enqueue` lỗi | F16 `MarkInvocation(failed)`; stage_run failed |
| `E_SNAPSHOT_MISSING` / `E_WORKER_UNKNOWN` | thiếu snapshot và không resolve được từ `fdef_` | `Prepare` error |
| run.failed (engine/auth/model) | daemon preflight/auth/model provider từ chối | đường run hiện có; invocation `failed` + `error_code` |

## 12. Test plan

**Go unit** (`internal/factory/worker/*_test.go`): precedence engine/model/profile; kế thừa `x-aegis` (object replace); role default profile; router branches (rule first-match, taskClass/stage/model/workerRole, complexity fallback, prompt default, invalid targets `E0524/E0526`); skill discovery/precedence/activation ranking + caps; prompt order golden + trimming + `E_PROMPT_TOO_LARGE`; snapshot digest ổn định + bất biến; budget clamp; auth forwarding validation.
**Contract**: fixture worker OFS chỉ dùng core fields → validate + chạy với default engine `claude`; `workerRole` sai enum → lỗi; engine enum parity với `engine_matrix.mjs` (test đọc file); `engine_matrix_test.mjs` cập nhật model/effort args; `env_allowlist_test.mjs` không leak env mới.
**Integration** (`tests/integration/f17_*.mjs` / Go): (1) work item → snapshot → `Prepare` → mock engine → `worker_invocations` queued→succeeded; (2) đổi definition sau snapshot → prompt cũ giữ nguyên; (3) rule `stage: review → codex` ⇒ `DispatchTask.Engine=codex`; (4) `readonly` + router sang `agy` → `E_PROFILE_UNSUPPORTED`, không enqueue; (5) prompt quá lớn → không enqueue; (6) node labels: node A [linux] không đủ [linux,docker], node B đủ → chỉ B nhận; (7) grounding xuất hiện **đúng 1 lần, cuối**, có tag; (8) `Spent ≥ cap` → `E_BUDGET_EXHAUSTED`; (9) migration 0018 bootstrap DB sạch (chạy cùng migration test hiện có), unique `run_id`, FK.
**Manual**: `GET /api/v1/workers?factory_id=…`; soát outcome `worker_invocations.router_decision`.
**Gate**: `go test -race ./...`, `node --test tests/integration/*.mjs`, `make lint`; `gitnexus detect_changes()` trước commit (anchor §3.12).

## 13. Acceptance criteria (checklist)

- [ ] `workers/<name>/worker.md` OFS 0.2.0 validate đúng; worker không có `x-aegis` vẫn chạy với default an toàn (engine `claude`, profile role-default).
- [ ] `workerRole` enum OFS; `task-worker`/`researcher` chỉ là tên — không đưa vào enum; `GET /api/v1/workers` trả đúng role.
- [ ] Harness alias `claude-code→claude`, `codex→codex`; type lạ → lỗi nêu rõ; engine ∉ matrix → `E0520`.
- [ ] Worker snapshot tạo đúng per work item × worker, digest ổn định, không secret value, bất biến khi đổi definition.
- [ ] `x-aegis` kế thừa factory→workerDefaults→worker (object/list replace) và cross-level precedence được test.
- [ ] Router: first-match `taskClass/stage/model/workerRole`, `default` fallback, decision ghi đủ `via/ruleIndex/resolved`; target không concrete bị reject; không fallback im lặng khi engine unavailable.
- [ ] Prompt đúng thứ tự 5 block; `worker instructions`/stage prompt không bị cắt; cap 12.000; grounding cuối + bọc tag + chỉ 1 lần.
- [ ] Skill shared + worker-scoped; worker thắng; invalid skill reject; catalog/activation/caps đúng; `allowed-tools` không bypass PolicyGate.
- [ ] `DispatchTask` có Profile/Model/ReasoningLevel/RunnerLabels/WorkerInvocationID; `POST /runs` không còn drop `profile`; daemon áp model/effort đúng engine (hoặc từ chối engine không hỗ trợ).
- [ ] `readonly` fail-closed sau router; mặc định review/verify `readonly`; engine `none` bị chặn trước enqueue.
- [ ] Budget: `x-aegis.budget.maxUsdPerTask` chỉ hạ cap; `Spent ≥ cap` chặn; F17 không gọi `SetLimit`.
- [ ] Runner labels: node báo label qua tunnel; chỉ node khớp nhận dispatch; không khớp → retry/failed (không gửi nhầm node).
- [ ] `GET /api/v1/workers` đúng auth/workspace scoping/404/400; không rò secret; response schema test.
- [ ] Không thêm MCP tool F17; MCP registry + PolicyGate tests vẫn xanh.
- [ ] Migration 0018 up-only, 1 transaction, bootstrap sạch; `go test -race ./...`, integration tests, `make lint` xanh.
- [ ] Load-bearing rule mới (R22: worker chỉ dispatch từ snapshot+engine matrix; readonly fail-closed sau router; R30: khi `egressBroker.enabled=true` container không nhận secret thật và không hạ cấp `isolation`) có `Enforced by` trỏ test thật.
- [ ] Tiered isolation (`container|gvisor|microvm`) không downgrade âm thầm; hybrid router `local|cloud` chặn `tier: cloud` trên workspace `sovereign`; warm pool (khi bật) không tái sử dụng state giữa 2 run.

## 14. Task breakdown (ước lượng ~7–8 dev-days)

| ID | Việc | Est | Phụ thuộc |
|---|---|---|---|
| T1 | `0018_worker_runtime.sql` + store Postgres/in-mem + migration/bootstrap test | 0.5d | F15/F16 tables |
| T2 | `internal/factory/worker/config.go`: OFS worker model, `x-aegis` merge, engine/profile default, diagnostics `E05xx` | 1.0d | F15 Parse/Tree |
| T3 | Skills loader/validator/selection + tests | 0.75d | T2 |
| T4 | Router loader/resolver/decision + tests | 0.75d | T2 |
| T5 | Prompt composer + token budget + golden tests | 0.75d | T2, T3 |
| T6 | `DispatchTask` delta, http profile fix, `PickNodeFor` labels, tunnel/daemon label, queue handler | 1.0d | — |
| T7 | Daemon model/effort: engine_matrix modelArgs, daemon/agent-run/container/deepseek, doc mirror + tests | 1.0d | T6 |
| T8 | `GET /api/v1/workers` route + wiring + tests | 0.5d | T2, F15 store |
| T9 | `Prepare` orchestrator + `EnsureSnapshots`/`MarkInvocation` + integration tests | 1.0d | T1–T5 |
| T10 | Load-bearing rules R22/R30, cross-doc, review/buffer | 0.5d | all |
| T11 | *(Bổ sung)* Tiered isolation runtime + Warm Sandbox Pool + Host Egress Broker (workload JWT + credential injection + `mcpServers`/`networkPolicy` gate) | 2.0d | T6, T7 |

## 15. Rủi ro & câu hỏi mở

**Rủi ro.** (R1) OFS 0.2.0 không định nghĩa router local; F17 theo format `x-aegis`-only do F15 chốt (khác Warp top-level) — definition copy từ Warp cần chuyển. (R2) `type: prompt`/`complexity` cần LLM classifier nhưng F17 chưa có → luôn `default`; chi phí/quality có thể lệch kỳ vọng — chờ F18 judge. (R3) model id không validate tĩnh được theo provider (R12) → lỗi 400 có thể xảy ra lúc chạy; giảm bằng doc + selector capability. (R4) `runnerLabels` cần F15 runner label + node label (D6) — nếu một phía chưa ship, worker có label sẽ không có node. (R5) `x-aegis.taskClass/complexity/reasoningLevel` + router `engine/rules` là **bổ sung F17** (F15 đã đồng ý mở schema — E0303 nếu chưa). (R6) hai đường grounding (`append_context` vs composer) phải chọn một. (R7) `mcpServers` mới chỉ snapshot, chưa inject — kỳ vọng hụt nếu không nêu. (R8) `worker_snapshots` nhân bản instructions/skills theo work item → tăng storage; retention theo F16.

**Câu hỏi mở cần lead chốt.** Q1: xác nhận `task-worker`/`researcher` là tên worker, map `workerRole` theo enum OFS (`implement`/`custom`/`triage`)? Q2: `when.model` semantics (requestedModel từ `harness.model`/`ModelHint`) — giữ hay bỏ; LLM classifier để F18? Q3: `runnerLabels` thuộc F17 hay F19 (và field label của runner F15 tên gì)? Q4: worker `maxUsdPerTask` chỉ được **hạ** cap so với work item (W9) — đồng ý không? Q5: `mcpServers` per-run injection — nhận hay defer? Q6: có thêm `aegis_worker_list` MCP tool không (ngoài anchor)? Q7: snapshot retention/purge khi work item archived? Q8: `EnsureSnapshots` gọi eager lúc tạo work item (F16 cần gọi) — chốt seam? Q9: có cần audit action `worker.route.selected` cho router decision không? Q10: F16 đặt output-envelope trong `StageSpec.Prompt` (cuối block [2]) hay tách ra block [6] sau grounding cho sát cuối prompt? Q4b: có thêm giá trị profile để tắt default readonly của review/verify (F15 enum v1 chỉ `readonly`)?

## 16. Tham chiếu

- Anchor: `docs/superpowers/specs/2026-12-21-aegis-software-factory-spec-index.md` (§3.2 x-aegis, §3.6 migration, §3.7 API, §3.8 MCP, §3.10 invariants).
- F15: `docs/superpowers/specs/2026-12-21-aegis-f15-factory-definition-design.md` (worker schema, `x-aegis` schema, `Parse`, diagnostic codes).
- F16: `docs/superpowers/specs/2026-12-21-aegis-f16-work-item-blueprint-design.md` (stage_runs, budget_task_id, Prepare seam).
- Code: `node-daemon/executors/engine_matrix.mjs`, `node-daemon/tool_policy.mjs`, `node-daemon/env_allowlist.mjs`, `node-daemon/daemon.mjs`, `node-daemon/agent-run.mjs`, `internal/queue/scheduler.go`, `internal/cluster/node_registry.go`, `internal/router/tunnel.go`, `docs/architecture/engine-provider-matrix.md`, `tests/integration/engine_matrix_test.mjs`, `tests/integration/tool_policy_test.mjs`, `tests/integration/env_allowlist_test.mjs`.
- Ngoài: OFS v0.2.0 `SPEC.md` §4 (Skills Precedence), §5.2 Workers; `schemas/worker.schema.json`; `schemas/common.schema.json` (`workerRole`, `harnessOverride`, `mcpServers`); Agent Skills `docs/specification.mdx`; Warp `routers/<name>.yaml` / custom routers.

## 17. OpenBot Adoption Backlog — Top 10 hạng mục (`F17-Δ4`, `2026-12-24.1`)

Nguồn tham chiếu: `openbot-hub/openbot` (`provider-temp.ts`, `openbot-mcp.md`, `provider-diagnostics.ts`, `provider-cli-canary.yml`, `turn-slots.ts`, `acp-permission-question.ts`, `acp-session-steering.ts`, `attention-queue.ts`, `provider-account-pool.ts`, `background-compaction.ts`, `cache-expiry-compaction.ts`, `skills-and-plugins.md`, `providers.md`).

| # | Hạng mục | Ưu tiên | Yêu cầu kỹ thuật & hợp đồng | Vị trí trong AEGIS |
|---|---|---|---|---|
| 1 | **Provider Temp Isolation & Disk Guard** | **P0** | Cấp `TMP/TEMP/TMPDIR` riêng (`0700`) cho từng run; kiểm tra dung lượng trống (mặc định ≥ `1 GiB`, env `AEGIS_PROVIDER_TEMP_MIN_FREE_BYTES`); fail rõ lỗi `temp_disk_space` nếu không đủ; tự xóa khi run kết thúc; quét dọn thư mục `run-*` tồn đọng lúc daemon khởi động. | `node-daemon/provider_temp.mjs`, `node-daemon/daemon.mjs` |
| 2 | **Grant / Suspend Re-check & External MCP Isolation** | **P0** | Kiểm tra trạng thái principal (`suspended`) **lúc nhận `POST /api/v1/runs` và lúc `DispatchHandler.ProcessTask` lấy job từ queue** — từ chối/bỏ qua nếu principal vừa bị khóa khi job đang chờ. Session từ caller ngoài không nhận MCP server nội bộ và không được truyền đường dẫn host. | `internal/queue/worker.go`, `internal/router/http_router.go`, `internal/router/admin_console_data_routes.go` |
| 3 | **Structured Provider / MCP / Telemetry Diagnostics** | **P0** | Hàm thuần phân loại lỗi thành `{category, retryable, summary}`: `quota`, `rate_limit`, `auth`, `mcp_auth`, `mcp_timeout`, `mcp_unavailable`, `mcp_unreachable`, `mcp_failed`, `model_unavailable`, `network`, `telemetry_noise`, `unknown`. Gắn `diagnostic` vào event `failed` và lọc nhiễu OTel/telemetry khỏi luồng lỗi run. | `node-daemon/diagnostics.mjs`, `node-daemon/daemon.mjs`, `admin-console/src/components/EventStream.tsx` |
| 4 | **Provider CLI Canary CI + Blocklist** | P1 | Workflow cron 6 giờ kiểm thử phiên bản CLI mới nhất (`claude`/`codex`/`agy`/`opencode`) bằng fake model loopback (không tốn token); mở issue sau 2 lần fail liên tiếp; thêm `provider-runtime-blocklist.json` để cảnh báo/chặn phiên bản hỏng. | `.github/workflows/`, `node-daemon/` |
| 5 | **Human-First Queue Priority (`TurnSlots`)** | P1 | Khi node chạm trần concurrency, lượt của con người (`kind == "human"`) luôn được ưu tiên chạy trước job automation/agent, cùng loại FIFO theo thời gian tạo. | `internal/queue/scheduler.go`, `DispatchHandler` |
| 6 | **Permission-as-Question & Live Steering Bridge** | P1 | Nối event `run.question.asked` / `requestPermission` từ `acp.mjs` sang Approval UI và thêm API + ô nhập Follow-up/Steer (`_session/steering`) trên `/admin/runs/:id`. | `internal/router/`, `admin-console/src/screens/RunDetail.tsx` |
| 7 | **Unified Attention Queue** | P1 | Gom approvals đang chờ, `run.question.asked`, run `FAILED` và kết quả chưa đọc thành 1 feed/badge duy nhất trên `AppShell`. | `admin-console/src/components/AppShell.tsx`, `internal/router/` |
| 8 | **Quota-Aware Multi-Account Pool** | P1 | Chọn account/key theo `resetsAt` với buffer 15% (cửa sổ ≤24h) / 5% (dài hạn) và chế độ `spread` (`roomLeft / (activeRuns + 1)`), tích hợp trong Egress Broker (`W14`). | Egress Broker (`W14`), `internal/budget/` |
| 9 | **Background Pre-Compaction & Cache-Expiry Compaction** | P2 | Nén nền khi context đạt 65% ngưỡng; với phiên ≥100k token & Prompt Cache TTL ≥60 phút, hẹn nén ở 90% TTL trước khi cache hết hạn. **Thay bằng AG-06 (2026-12-29):** hai bộ hẹn giờ này chỉ ghi log nên đã bỏ; CLI tự nén, node chỉ nén hội thoại của `deepseek`. | `node-daemon/`, quản lý `session_id` dài hạn |
| 10 | **Cross-Engine Skill Sync & MCP Tool Discovery** | P2 | Cảnh báo skill nằm sai thư mục khi đổi engine (`claude`/`codex`/`opencode`/`agy`); bọc schema MCP sau 3 meta-tool (`tool_search` → `tool_describe` → `tool_call`). | `internal/factory/worker/`, `internal/router/mcp_tools.go` |

## 18. OpenBot Adoption Backlog — Wave 2 (20 hạng mục, `F17-Δ5`, `2026-12-24.2`)

Nguồn tham chiếu: `openbot-hub/openbot` (`docs/routines.md`, `docs/hosted-servers.md`, `docs/architecture/providers.md`, `agent/memory-review.ts`, `src/main/local-skill-library.ts`, `mcp-oauth-redirect-server.ts`, `server-mode.ts`, `usage-pricing.ts`, `cua-driver`).

### P0 — Độ tin cậy runtime & bảo mật cốt lõi (`#1`–`#4`)

| # | Hạng mục | Ưu tiên | Hợp đồng kỹ thuật | Vị trí trong AEGIS |
|---|---|---|---|---|
| 1 | **Structured Session Handoff Packet (`32k` chars)** | **P0** | Gói bàn giao cố định trần `32.000` ký tự (`24k` recent messages, `4k` older excerpts, `2k` work steps, `2k` instructions/refs) khi thay phiên hoặc chuyển engine/model giữa chừng. | `node-daemon/handoff.mjs` |
| 2 | **Single-Source MCP Injection & `MASKED_MCP_SECRET`** | **P0** | Registry DB/memory là SSOT (`projection_mcp_servers`), inject động cấu hình MCP theo từng engine (`claude`/`codex`/`opencode`/`agy`); che secret header/env thành `••••••••` với user thường. | `internal/router/mcp_registry.go` |
| 3 | **Transient Provider Retry & Live `retryUpdate`** | **P0** | Retry lỗi tạm thời (`502`/`504`, timeout, `429`, tối đa 10 lần / 90s) và phát event `retryUpdate` (`provider.internal`, `provider.rate-limit`, `attempt`) lên `EventStream`. | `node-daemon/run_recovery.mjs`, `admin-console/src/components/EventStream.tsx` |
| 4 | **Boot Orphan Recovery & CLI-Swap Drain Gate** | **P0** | `SweepOrphanedRuns` đánh dấu run/routine treo là `orphaned` khi boot; cờ drain/replacing-CLI trên node ngăn dispatch mới khi đang nâng cấp binary. | `internal/cluster/dispatcher.go`, `internal/cluster/node_registry.go` |

### P1 — Đa node, tự động hóa & UX (`#5`–`#13`)

| # | Hạng mục | Ưu tiên | Hợp đồng kỹ thuật | Vị trí trong AEGIS |
|---|---|---|---|---|
| 5 | **Scoped Work-Steps Capture (`provider-work-steps/v2`)** | P1 | Lưu bước thực thi tách theo `sha256(aegis_session_id)` tránh va chạm giữa các engine/node dùng chung `AEGIS_AGENT_SESSIONS`. | `node-daemon/work_steps.mjs` |
| 6 | **Remote OAuth Callback Relay (`sign-in-relay-v1`)** | P1 | Relay callback OAuth từ trình duyệt local về node/VPS headless qua state nonce dùng một lần + loopback TTL. | `internal/router/oauth_relay.go` |
| 7 | **Crash-Safe FIFO Follow-up Queue & Approval Reconnect** | P1 | Hàng đợi follow-up bền vững (enqueue/pause/resume/cancel/drain) và lưu trữ thẻ Approval mở qua reconnect/reload. | `internal/queue/followup_queue.go`, `internal/approval/card_state.go` |
| 8 | **Subagent-Aware Idle State & Token Rollup** | P1 | Chỉ coi run `idle` khi cả turn chính và background subagent/shell hoàn tất; cộng dồn token subagent vào run cha. | `node-daemon/executors/subagent_tracker.mjs`, `internal/budget/run_accounting.go` |
| 9 | **Daemon Heartbeat Watchdog (`10m` Dead-Man Switch)** | P1 | Chạm file heartbeat định kỳ; watcher phát hiện treo quá ngưỡng (mặc định `10m`) và kích hoạt thoát để supervisor restart. | `node-daemon/watchdog.mjs` |
| 10 | **Immutable Local Skill Library & Revision Pinning** | P1 | Lưu revision bất biến `<uuid>/<rev>/bundle.zip` (hash SHA-256), `create`/`revise`/`install`, pin revision và không ghi đè file sửa cục bộ. | `internal/factory/worker/skill_library.go` |
| 11 | **Quiet Routine Exit (`routine_no_update`) & Side-Thread** | P1 | Cho phép automation thoát im lặng (`routine_no_update`) khi không có thay đổi mới và gán `thread_scope='side'` để tránh làm trôi hội thoại chính. | `internal/automation/routine_policy.go` |
| 12 | **Background Memory Review & LRU Curation** | P1 | Trigger review sau `20` turn, `15m` idle, reset chat hoặc đóng side-thread (bỏ qua routine/channel nhiễu); archive LRU mục không khóa khi vượt cap. | `internal/knowledge/memory_review.go` |
| 13 | **Channel Event Triggers (`update_trigger`) & Approval Gate** | P1 | Bộ lọc kênh (Slack phrase/reaction/channel, Gmail allowed senders, GitHub PR checks) + cổng approval bắt buộc cho hành động gửi/ghi ra ngoài. | `internal/automation/channel_trigger.go` |

### P2 — Chi phí, quy mô, bảo mật & multimodal (`#14`–`#20`)

| # | Hạng mục | Ưu tiên | Hợp đồng kỹ thuật | Vị trí trong AEGIS |
|---|---|---|---|---|
| 14 | **Model Pricing Catalog (`usage-pricing.ts`) & Background Tier** | P2 | Bảng giá input/output tập trung cho `claude`/`codex`/`agy`/`opencode` + chọn model giá rẻ cho tác vụ nền. | `internal/budget/pricing.go` |
| 15 | **Multi-Worktree Binary & State Pinning** | P2 | Cô lập binary version pin, staging dir và state path theo từng worktree/node. | `node-daemon/worktree.mjs` |
| 16 | **Encrypted Credential Envelope (`0o600`) & Keyring Probe** | P2 | Bọc token AES-256-GCM mode `0600` + chẩn đoán mất keyring trên Linux headless. | `node-daemon/credential_envelope.mjs` |
| 17 | **Privacy-First Telemetry Opt-Out (`DO_NOT_TRACK`)** | P2 | Heartbeat tối thiểu không PII/prompt/secret; `DO_NOT_TRACK=1` ưu tiên tắt tuyệt đối. | `internal/metrics/telemetry_policy.go` |
| 18 | **Raw Media Attachment Pass-Through Limits** | P2 | Kiểm tra giới hạn `100 MB/file`, `250 MB/msg`, `10 files/msg`, không decode/chặn lúc import. | `internal/router/media_limits.go` |
| 19 | **Screen Region Capture & Redaction Markup** | P2 | Helper crop/redact vùng nhạy cảm trước khi đính kèm ảnh vào prompt run trên console. | `admin-console/src/lib/image_redact.ts` |
| 20 | **Optional Computer-Use Sidecar (`cua-driver`)** | P2 | Adapter tùy chọn cho node có `cap:computer-use`, scale ảnh ≤ `1568px` long-edge và map tọa độ ngược chính xác. | `node-daemon/executors/cua_driver.mjs` |

## 19. OpenBot + Orca Wave 1 — `F17-Δ6` (17 mục P0, `2026-12-24.3`)

- **`#1` Blocklist populated:** `opencode: ["2.3.0","2.3.1","2.3.2"]`, `mistral: ["3.1.5"]` (`node-daemon/provider-runtime-blocklist.json`).
- **`#2` ACP Minimum Floors:** `opencode >= 1.18.31 / 2.0.14`, `cursor >= 2.0.13 / 2026.10.21`, `agy >= 1.5.5` (`node-daemon/runtime_blocklist.mjs`).
- **`#3` `agy acp` native (`1.6.3`):** preset `antigravity` dùng `['acp', '--stdio', '--disable-telemetry']` (`node-daemon/executors/acp_flavors.mjs`).
- **`#4` `agy` env sanitizer:** `node-daemon/agy_env_sanitizer.mjs` (loại key trùng khác hoa/thường trên Windows, `GOOGLE_*`/`AGY_ACP_*`/`GEMINI_API_KEY`, Crashpad pipe).
- **`#11`–`#12` `agy` quota groups & worst-bucket:** `internal/budget/quota_groups.go` (`gemini` / `3p` / `all`, `DeriveMostConstrainedWindow`).
- **`#21` BusyMessageMode:** `internal/queue/busy_mode.go` (`queue|steer|interrupt`).
- **`#22` Approval Automation Store:** `internal/approval/automation_store.go` (v3, fail-closed `DENY_ALL`, chặn khi đang xóa agent).
- **`#23` Cron Schedule Spread:** `internal/automation/schedule_spread.go` (FNV-1a jitter, `once` giữ nguyên đúng hạn).
- **`#31` Batched Relay ACKs:** `node-daemon/ack_batch.mjs` (`1000ms` cadence, `25ms` coalesce, max batch `64`).
- **`#32` Two-tier Watchdog + OS Sleep:** `node-daemon/watchdog.mjs` (`stall`→`hang`, bỏ qua `suspend`).
- **`#33`–`#34` Blue/Green WS Handoff & Wave Drain:** `internal/router/tunnel_drain.go` (`1012`, CPU steal ≤ `10%`, `ComputeDrainWaves`).
- **`#41` MCP Tool Restriction Guard:** `internal/router/mcp_registry.go` (`HasToolRestriction()`).
- **`#52` Tool Output Limits & Paging:** `internal/router/tool_output_limits.go` (`20k` cap, `16k`/page, `20` items, rune-safe).
- **`#61` Hardened Quiet Marker:** `internal/automation/routine_policy.go` (bỏ qua code block, bắt token dính `NO_REPLYgm`, chặn regex backtrack).
- **`#81` Repo Tool Requirements:** `node-daemon/preflight.mjs` (`inferRepoToolRequirements`).

## 20. OpenBot + Orca Wave 2 — `F17-Δ7` (22 mục P1, `2026-12-24.4`)

`#5` `agy_retry_observer.mjs` · `#6` `subagent_tracker.mjs` (`2000ms` grace) · `#9` `tool_field_normalizer.mjs` · `#10` `security_warning.ts` · `#13` `inactive_quota.go` · `#15` `account_switch_blocker.go` · `#16` `host_limits.go` · `#20` `account_drift.mjs` · `#24` `tick_guard.go` · `#25` `lane_lock.go` · `#27` `orchestration_workers.go` · `#28` `stream_backpressure.mjs` · `#29` `swarm_kill.mjs` · `#35` `host_malloc_tunables.mjs` · `#36` `event_loop_probe.mjs` · `#38` `state_snapshot.go` · `#42` `dpapi_helper.mjs` · `#44` `csp_headers.go` (mounted `/admin`) · `#45` `provider_redact.go` · `#47` `mcp_access.go` · `#48` `worktree_trust.mjs` · `#50` `oauth_proxy.go`.

## 21. OpenBot + Orca Wave 3 — `F17-Δ8` (17 mục P1, `2026-12-24.5`)

`#51` `osc7501_precedence.mjs` · `#53` `tool_hook_gate.mjs` · `#57` `capability_trace.go` · `#59` `hook_spool.mjs` · `#62` `webhook_history.go` · `#64` `asker_prompt.go` · `#68` `anti_loop.go` · `#71` `persona_files.go` · `#72` `fact_line_parser.go` · `#82` `disk_analysis.mjs` · `#83` `folder_workspace.mjs` · `#84` `owned_runtime_cleanup.mjs` · `#86` `branch_claims.go` · `#90` `windows_path_merge.mjs` · `#91` `image_redact.ts` (fit `2048px`/blank guard) · `#92` `diff_annotations.ts` · `#95` `crash_breadcrumbs.mjs`.

## 22. OpenBot + Orca Waves 4–6 — `F17-Δ9`, `F17-Δ10`, `F21+` (`44` mục, `2026-12-24.6`)

- **Wave 4 (`F17-Δ9`, 23 P2):** `#7` `managed_cli_registry.mjs` · `#8` `version_compare.mjs` · `#14` `reset_credits.go` · `#17` `media_credit_gate.go` · `#18` `compaction_prefs.mjs` · `#19` `legacy_wsl_auth_drain.mjs` · `#26` `once_wait.go` · `#30` `connect_retry.mjs` · `#37` `stall_stack.mjs` · `#39` `tests/load/scale_step_plan.mjs` · `#40` `idle_restart.mjs` · `#43` `linux_secret_service.mjs` · `#46` `release_policy.go` · `#49` `github_device_flow.mjs` · `#54` `github_mcp_compact.go` · `#56` `plugin_consent.go` · `#58` `relay_markers.mjs` · `#63` `slack_card_limits.go` · `#65` `card_fallback.go` · `#66` `connector_contracts.go` · `#67` `workflow_wait.go` · `#69` `status_webhook.go` · `#70` `routine_calendar.go`.
- **Wave 5 (`F17-Δ10`, 15 P2):** `#73` `skill_learner.go` · `#74` `session_search.go` · `#75` `session_page.go` · `#76` `instance_transfer.go` · `#77` `import_validator.go` · `#78` `github_skill_source.go` · `#80` `saved_projection.go` · `#85` `vm_wake_pairing.go` · `#87` `forge_detect.go` · `#88` `wsl_browser_relay.mjs` · `#89` `archive_hook_env.mjs` · `#94` `notify_dedup.go` · `#96` `perf_notice.go` · `#99` `quick_open.ts` · `#100` `visual_card.ts`.
- **Wave 6 (`F21+`, 6 P3):** `#55` `plugin_manifest.go` · `#60` `vault_broker.go` · `#79` `dashboard_auth.go` · `#93` `design_mode.ts` · `#97` `dictation_cleanup.ts` · `#98` `emulator_sidecar.mjs`.

## 23. OpenBot + Orca UI & System Waves A–E — `F17-Δ11` .. `F17-Δ15` (`#101`–`#200`, `2026-12-24.11`)

- **Wave A (`F17-Δ11`, 20 UI P0):** canonical CSS tokens light/dark (`index.css`), `scripts/check-ui.mjs`, `SecuritySurface.tsx`, `UiBlockCard.tsx`, `ShortcutKeyCombo.tsx`, `ErrorReference.tsx`, `ErrorBoundary.tsx` (live `App.tsx` + `AppShell.tsx`), `StatusBar.tsx` (live `AppShell.tsx`), `ui_feedback.ts`, `store/chunked.ts`, `status_transaction.ts`.
- **Wave B (`F17-Δ12`, 30 UI UX):** `DynamicIsland.tsx`, `ReferenceChip.tsx`, `SettingsGroup.tsx`, `AgentCommandFailure.tsx`, `HostRuntimeBadge.tsx` (live `Nodes.tsx`), `ui_ux_wave_b.ts`, `admin-console/docs/UI_PRIMITIVES.md`.
- **Wave C (`F17-Δ13`, 16 System P0 + `0025`):** `0025_ui_system_next_100.sql` (applied Postgres), `released_schemas_test.go`, `fence_broker.go`, `retention.go`, `card_scrub.go`, `channel_scope.go`, `coalesced_passes.mjs`, `atomic_json.mjs`, `captcha_guard.mjs`, `origin_guard.mjs`, `instance_lock.mjs` (live `daemon.mjs`), `lifecycle_gate.mjs` (live `daemon.mjs`), `machine_metrics.mjs` (live `daemon.mjs`), `cli_update_check.mjs`, `workspace_sandbox_guard.mjs`, `agy_turn_usage.mjs`.
- **Wave D (`F17-Δ14`, 18 System P1):** `relay_ha_wave_d.go`, `storage_wave_d.go`, `docs/runbooks/truth-object-restore.md`, `system_guards_wave_d.mjs`, `provider_internals_wave_d.go`.
- **Wave E (`F17-Δ15`, 16 System P2/P3):** `wave_e_system.go`, `docs/runbooks/local-sqlite-tuning.md`, `system_wave_e.mjs`, `template_validator.go`.

## 24. Orca + OpenBot UI & System Waves F–J — `F17-Δ16` .. `F17-Δ20` (`#201`–`#300`, `2026-12-24.16`)

- **Wave F (`F17-Δ16`, 20 UI P0/P1):** composed `quick_open.ts` + gutter/focus (`AppShell.tsx`), `DelayedLoadingStatus.tsx`, `ConfirmDialog.tsx`, `MenuItemBlockedReason.tsx` (`Runs.tsx`), `ChartSize.tsx` (`FactoryMetrics.tsx`), `NativeChatRecoveryBanner.tsx` (`RunDetail.tsx`), `SetupGuidePanel.tsx` (`System.tsx`), `useStatusAnnouncement.tsx`, `useSidebarResize.ts`, `queryClient.ts` pause polling, `recent_input.ts` (`↑` recall), `wave_f_primitives.ts`.
- **Wave G (`F17-Δ17`, 30 UI Charts/I18n/Flows):** `RadialProgress.tsx` (live `Nodes.tsx`), `chart_format.ts` (live `System.tsx`), `WaveGCharts.tsx`, `wave_g_ui.ts` (vim `j`/`k` in `QuickOpen`, `dir="auto"` in `EventStream`), `i18n/messages.ts` (`en`/`vi`).
- **Wave H (`F17-Δ18`, 21 System P0):** `async_io_probe.mjs` (live `daemon.mjs`), `bounded_log_writer.mjs` (live `daemon.mjs`), `acp.mjs` safe stdin & optional `skipOversized`, `etag_middleware.go` (live Weak ETag `304`), `support_bundle.go` (live `/api/v1/system/support-bundle` + button in `System.tsx`), `concurrency_wave_h.mjs`, `priority_semaphore.go`, `db_scrub_compact.go`, `provider_fakes/conformance.mjs`, `release-upgrade-safety.md`, `test-antipatterns-and-perf-contracts.md`.
- **Wave I (`F17-Δ19`, 19 System P1 + `0026`):** `0026_ops_runtime_201_300.sql` (applied Postgres), `released_schemas_test.go`, `agent_notifications.go` (live `/api/v1/agents/:agentId/notifications`), `relay_trace_wave_i.go`, `db_replay_wave_i.go`, `workflow_dag.go`, `settings_reconcile.go`, `concurrency_wave_i.mjs`.
- **Wave J (`F17-Δ20`, 10 System P2/P3):** `system_wave_j.mjs`, `wave_j_system.go`, `docs/runbooks/telemetry-cutover-gates.sql`.

## 25. Orca + OpenBot Architecture & UI Waves K–P — `F17-Δ21` .. `F17-Δ26` (`#301`–`#500`, `2026-12-24.21`)

- **Wave K (`F17-Δ21`, 25 Arch P0):** `client.ts` (`Retry-After` + single-flight refresh), `hook_events.mjs` (rotation/truncation-safe tail reader), `tunnel_drain.go` (`AdminGoAwayState`, `BoundedIngressQueue`, `BatchResumeIDs` + live `/api/v1/system/drain-status`), `same_secret.go`, `ed25519_sig.go`, `auth_event_journal.go`, `arch_p0_wave_k.go`, `arch_p0_wave_k.mjs`.
- **Wave L (`F17-Δ22`, 13 UI P0):** live `AppShell.tsx` (`document.title`, `narrow-window < 960px`, `ToastHost`, `DefaultServerRecovery`, modal `j`/`k` vim keys), `Runs.tsx` (`/` search + status filters), `RunDetail.tsx` (`FollowUpsPanel` live `/followups`, `TasksPanel`), `EventStream.tsx` (`activity-group-timeline`), `Nodes.tsx` (`CopyActionButton`, `Sparkline`), `System.tsx` (`AgentUsagePanel`, `ServerVaultPanel`), `RailPage.tsx`.
- **Wave M (`F17-Δ23`, 44 Arch P1):** `arch_p1_wave_m.mjs`, `arch_p1_wave_m.go`, `messaging_wave_m.go`, `sync_wave_m.ts`.
- **Wave N (`F17-Δ24`, 31 Arch P2/P3):** `arch_p2_wave_n.mjs`, `arch_p2_wave_n.go`, `wave_n_helpers.ts`.
- **Wave O (`F17-Δ25`, 42 UI P1):** `wave_o_ui.ts`, `WaveOCharts.tsx`, `ServerVaultPanel.tsx`.
- **Wave P (`F17-Δ26`, 45 UI P2/P3 + `0027`):** `wave_p_ui.ts`, `0027_arch_ui_301_500.sql` (applied Postgres: `auth_event_journal`, `messaging_idempotency_keys`, `operator_presence_sessions`), `released_schemas_test.go` (`0016`–`0027`).
