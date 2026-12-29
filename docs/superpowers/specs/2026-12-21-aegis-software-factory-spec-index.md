# AEGIS Software Factory — Spec Index & Shared Contracts (F15–F20)

> **Ngày:** 2026-12-21
> **Trạng thái:** Decisions locked (user, 2026-12-21). Đây là contract anchor cho 6 spec F15–F20.
> **Direction doc:** docs/architecture/aegis-software-factory-direction.md
> **Concept nguồn:** docs.warp.dev Factories; Open Factory Spec v0.2.0 (github.com/warpdotdev/open-factory-spec)
> **Progress tracker:** [2026-12-22-aegis-software-factory-progress.md](./2026-12-22-aegis-software-factory-progress.md)

## 0. Mục tiêu chương trình

Chuyển AEGIS từ "gateway điều phối agent run" thành **Platform Software Factory**: work item → blueprint → workers → gates → evaluation → improvement, **tương thích Open Factory Spec 100%**.

## 1. Quyết định khóa (user, 2026-12-21)

| ID | Quyết định | Hệ quả thiết kế |
|---|---|---|
| **D1** | **Open Factory Spec v0.2.0 tương thích 100%** | Definition hợp lệ theo spec phải chạy được. Mọi thứ AEGIS thêm nằm trong extension namespace (`x-aegis` / `x-aegis-*`), không làm hỏng validator của spec. Mỗi spec phải map field-by-field sang Open Factory Spec. |
| **D2** | **Foreman là agent hội thoại như Warp** | Foreman là một worker (`workerRole: foreman`) có conversation gắn work item; trao đổi qua source thread / API; nó chọn transition dựa trên outputs + ngữ cảnh; conversation được lưu. |
| **D3** | **Definition lưu cả hai** | Git-backed (repo + ref/commit, PR check) và managed (AEGIS DB snapshot). Cùng format. Snapshot **immutable** cho mỗi work item (đổi definition không ảnh hưởng work item đang chạy). |
| **D4** | **LLM judge khai báo được** | Scorer khai báo rõ judge LLM (provider/model/route); factory có thể đặt default; budget cho judge là bắt buộc. |
| **D5** | **Self-improvement tham số hoá** | `selfImprovement.mode ∈ {definition_pr, console_proposal}` — mở PR thật vào definition repo hoặc proposal record trong console; không tự áp dụng, luôn qua review. |
| **D6** | **Runners per factory** | `runners/<name>.yaml` khai báo `label`, `setup` commands, `networkPolicy` (và các trường spec); node-daemon đăng ký label; gateway match worker→runner. |
| **D7** | **Giữ lợi thế AEGIS** | approval broker, budget, audit hash-chain, capability token là bắt buộc; merge authority vẫn thuộc repo/branch protection; gates không cấp quyền merge. |

## 2. Bản đồ phase

| Phase | Spec file | Nội dung | Migration | Phụ thuộc |
|---|---|---|---|---|
| F15 | `docs/superpowers/specs/2026-12-21-aegis-f15-factory-definition-design.md` | Factory Definition as code: schema, loader, validator, snapshot, git+managed storage | `0016_factories.sql` | — |
| F16 | `docs/superpowers/specs/2026-12-21-aegis-f16-work-item-blueprint-design.md` | Work Item + Blueprint runtime + Foreman loop + gates | `0017_work_items.sql` | F15 |
| F17 | `docs/superpowers/specs/2026-12-21-aegis-f17-workers-skills-router-design.md` | Workers, skills, model router | `0018_worker_runtime.sql` | F15, F16 |
| F18 | `docs/superpowers/specs/2026-12-21-aegis-f18-scorers-benchmarks-design.md` | Scorers + Benchmarks | `0019_scorers_benchmarks.sql` | F16, F17 |
| F19 | `docs/superpowers/specs/2026-12-21-aegis-f19-integrations-automations-design.md` | Integrations + event automations + Factory endpoints/MCP | `0020_automation_triggers.sql` | F16 |
| F20 | `docs/superpowers/specs/2026-12-21-aegis-f20-self-improvement-metrics-design.md` | Self-improvement + metrics + artifacts/preview | `0021_self_improvement.sql` (+ `0022` Δ) | F18, F19 |
| F17–F20 Δ | *Spec Delta Queue trong `progress.md` §1.5* | Post-v1 Zite addenda (`F17-Δ1..Δ2`, `F19-Δ1..Δ2`, `F20-Δ1`) — giữ nguyên migration đã ship (R7) | `0022_f17_f20_zite_deltas.sql` | F17–F20 v1 |
| F21 | `docs/superpowers/specs/2026-12-23-aegis-f21-workspace-apps-workflows-design.md` | Workspace Business Systems (Zite-inspired): 3-tier integrations, 4 agent modes, Dynamic DB + Formula/Lookup/Rollup/Auto-ID + AI fields (`test-sample`), Named/Safety Backups, Safe Clone, `db_change` & outbound webhooks, Security Scan, Preview proxy | `0023_workspace_apps_workflows.sql` | F15–F20 + `0022` |

## 3. Hợp đồng dùng chung (normative)

### 3.1. Cây definition (theo Open Factory Spec v0.2.0)

```text
factory.yaml
imports/<alias>.yaml
stages/<name>.md
automations/<name>/automation.md
workers/<name>/worker.md            (+ workers/<name>/skills/)
runners/<name>.yaml
webhooks/<name>.yaml
skills/<name>/SKILL.md              (+ skills/<name>/shared.yaml)
scorers/<slug>/scorer.md
benchmarks/<suite-slug>/suite.yaml
benchmarks/<suite-slug>/tasks/<task-slug>.yaml
routers/<name>.yaml
self-improvement/agent.md
```

Một definition dùng một gốc duy nhất: `workers/` (hiện hành) hoặc `agents/` (legacy). Không trộn.

### 3.2. Extension namespace

- Mọi trường AEGIS thêm phải nằm dưới `x-aegis` (top-level trong factory.yaml), `x-aegis` trong frontmatter worker/scorer, v.v.
- `x-aegis` là optional. Definition không có `x-aegis` vẫn phải validate và chạy với default an toàn.
- Các khoá `x-aegis` đã chốt trong chương trình (dùng thống nhất mọi spec):
  - `x-aegis.workspaceId` — workspace sở hữu factory (managed mode).
  - `x-aegis.engine` — engine id trong engine matrix (`claude|codex|agy|qodercli|acp|deepseek|mock`).
  - `x-aegis.profile` — tool profile (`readonly` …) đưa vào `tool_policy.mjs`.
  - `x-aegis.model` — model id (khi engine nhận).
  - `x-aegis.budget` — budget override (§10.5).
  - `x-aegis.runnerLabels` — runner labels yêu cầu (F19→F17? dùng khi dispatch).

### 3.3. ID conventions (ULID)

| Entity | Prefix |
|---|---|
| Factory | `fac_` |
| Factory definition snapshot | `fdef_` |
| Work item | `wi_` |
| Stage run | `stgr_` |
| Gate decision | `gate_` |
| Scorer result | `scor_` |
| Benchmark suite / task / trial | `bench_` / `btask_` / `trial_` |
| Improvement proposal | `imp_` |
| Artifact | `art_` |
| Decision evidence | `dev_` |

(Prefix hiện có: `run_`, `tsk_`, `apr_`, `evt_` — giữ nguyên.)

### 3.4. WorkItem state machine (canonical)

`queued → running ↔ awaiting_gate | awaiting_human → running → done | cancelled | failed`; `blocked` là nhánh chờ xử lý (budget/quota/error cần người).

| State | Nghĩa |
|---|---|
| `queued` | Đã tạo, chờ foreman nhận |
| `running` | Foreman/stage đang chạy |
| `awaiting_gate` | Gate đang chờ người duyệt (approval pending) |
| `awaiting_human` | Foreman/worker đặt câu hỏi, chờ người trả lời |
| `blocked` | Cần người can thiệp (budget/quota/lỗi) |
| `done` | Hoàn tất (merge notification hoặc xác nhận) |
| `cancelled` | Bị huỷ |
| `failed` | Kết thúc lỗi |

### 3.5. Event types (work_item_events) — canonical

`work_item.created`, `work_item.started`, `stage.started`, `stage.completed`, `stage.failed`, `gate.opened`, `gate.decided`, `work_item.transition` (kèm decision evidence), `work_item.handoff`, `work_item.completed`, `work_item.cancelled`, `work_item.failed`.

### 3.6. Sở hữu bảng & migration

| Phase | Migration | Bảng
|---|---|---|
| F15 | `0016_factories.sql` | `factories`, `factory_definitions` |
| F16 | `0017_work_items.sql` | `work_items`, `work_item_events`, `stage_runs`, `gate_decisions` |
| F17 | `0018_worker_runtime.sql` | (tuỳ thiết kế) `worker_invocations` / snapshot worker config |
| F18 | `0019_scorers_benchmarks.sql` | `scorer_results`, `benchmark_suites`, `benchmark_tasks`, `benchmark_trials` |
| F19 | `0020_automation_triggers.sql` | mở rộng `automations` (factory_id, filters, target) + `integration_deliveries` |
| F20 | `0021_self_improvement.sql` | `improvement_proposals`, `metrics_snapshots` (+ `artifacts` nếu F20 sở hữu) |
| F17–F20 Δ | `0022_f17_f20_zite_deltas.sql` | `principal_spend_limits`, cột bổ sung (`skip_reason`, `is_test`, `purged_at`, broker call traces) — không sửa `0016`–`0021` (R7) |
| F21 | `0023_workspace_apps_workflows.sql` | `org_connections`, `workspace_connections`, `ws_tables`, `ws_fields`, `ws_records`, `ws_change_outbox`, `ws_db_snapshots`, `outbound_webhooks`, `workspace_security_scans`, `security_findings` |

Quy tắc migration: filename `[0-9]{4}_*.sql`, up-only, mỗi file một transaction, không sửa file đã ship (R7). Migration mới phải tự đủ (không phụ thuộc file mới song song).

### 3.7. API surface (mọi route dưới `/api/v1`, sau auth group — R1)

| Phase | Route canonical |
|---|---|
| F15 | `GET /api/v1/factories` · `POST /api/v1/factories` · `GET /api/v1/factories/{id}` · `GET /api/v1/factories/{id}/definitions` · `POST /api/v1/factories/{id}/definitions/validate` · `POST /api/v1/factories/{id}/definitions/apply` · `POST /api/v1/factories/{id}/definitions/sync` (git) |
| F16 | `POST /api/v1/factories/{id}/work-items` · `GET /api/v1/factories/{id}/work-items` · `GET /api/v1/work-items/{id}` · `GET /api/v1/work-items/{id}/events` · `POST /api/v1/work-items/{id}/followups` · `POST /api/v1/work-items/{id}/cancel` |
| F17 | `GET /api/v1/workers` (list workers của factory) — hoặc gộp vào definition read |
| F18 | `GET /api/v1/factories/{id}/scorers` · `GET /api/v1/scorers/{slug}/results` · `GET /api/v1/factories/{id}/benchmarks` · `POST /api/v1/factories/{id}/benchmarks/{suite}/runs` · `GET /api/v1/benchmarks/runs/{id}` |
| F19 | `POST /api/v1/webhooks/{source}` · `GET /api/v1/factories/{id}/automations` · `GET /api/v1/factories/{id}/integrations` |
| F20 | `GET /api/v1/factories/{id}/metrics` · `GET /api/v1/factories/{id}/improvements` · `GET /api/v1/factories/{id}/artifacts` |

### 3.8. MCP tools (mở rộng registry, prefix `aegis_`)

Hiện có (giữ nguyên): `aegis_dispatch`, `aegis_await`, `aegis_cancel`, `aegis_get_run`, `aegis_list_runs`. (`aegis_approve`, `aegis_delegate`, `aegis_suspend` đã gỡ: chỉ con người làm, qua REST.)

Thêm trong chương trình:

| Tool | Phase | Chức năng |
|---|---|---|
| `aegis_factory_list` | F15 | liệt kê factory trong workspace |
| `aegis_factory_validate` | F15 | validate definition (read-only) |
| `aegis_work_item_create` | F16 | tạo work item từ prompt |
| `aegis_work_item_get` | F16 | đọc trạng thái + events |
| `aegis_work_item_followup` | F16 | follow-up / trả lời câu hỏi |
| `aegis_work_item_hand_back` | F16 | tiếp quản local & trả lại (Factory MCP hand-back) |

### 3.9. Gates ↔ approval broker (bắt buộc)

- Mỗi gate pause = một approval record (F5 `capability.Approval`), `Action = "factory.gate"`, `TaskID = "wi:" + work_item_id`, payload chứa `work_item_id`, `stage`, `gate_id`.
- Decision: `approve` → `approved`; `deny` + reason ("requested changes") → `changes_requested`. Handler ghi `gate_decisions` + `work_item_events.gate.decided` + audit ledger.
- TTL/escalation/routing/decision-auth kế thừa toàn bộ từ approval broker hiện có.
- Gate KHÔNG cấp quyền merge; merge vẫn do repo/branch protection (D7).

### 3.10. Governance invariants (program-wide, normative)

1. Mọi stage_run phải link `run_id` (hệ run hiện có) — không tạo hệ run thứ hai; dispatch qua `queue.Enqueue` (điểm tắc duy nhất, R5-family).
2. Budget: mọi work item inherit budget §10.5; scorer/benchmark/self-improvement cũng tốn budget — phải trừ.
3. Policy gate R13 vẫn chạy với mọi MCP tool (kể cả tool work item mới).
4. Audit ledger: ghi `work_item.created`, mỗi transition (kèm evidence), `gate.decided`, `completed`.
5. Mọi route sau auth middleware (R1); mọi webhook phải verify HMAC (`approval.WebhookVerifier` pattern).
6. Snapshot definition immutable per work item.
7. Load-bearing rules mới phải có `Enforced by` trỏ test thật (meta-rule).

### 3.11. Module layout (đề xuất chung)

- `internal/factory/definition/` — schema, loader, validator (F15)
- `internal/factory/blueprint/` — evaluator (F16)
- `internal/factory/workitem/` — store + state (F16)
- `internal/factory/worker/` — worker config → dispatch (F17)
- `internal/factory/eval/` — scorers, benchmarks (F18)
- `internal/factory/integration/` — adapters (F19)
- `internal/factory/metrics/` — metrics (F20)
- `internal/router/factory_*.go` — HTTP; `internal/router/mcp_*.go` — MCP tools

### 3.12. Test & docs conventions

- Go: `go test -race ./...`; unit cạnh package; integration `tests/integration/*_test.mjs` hoặc Go test.
- `docs/architecture/load-bearing-rules.md` — thêm R16+ (mỗi rule có Enforced by).
- `make lint` (T9/S1/R14), `gitnexus detect_changes()` trước commit.
- Mỗi spec F15–F20 phải có: mục tiêu, quyết định, phạm vi in/out, data model, API/MCP, luồng, ma trận lỗi, test plan, acceptance criteria, task breakdown, rủi ro, câu hỏi mở.

### 3.13. Out-of-scope chương trình

- Desktop/terminal IDE; redesign toàn bộ console (chỉ minimal screens khi cần).
- Multi-repo programming ngoài spec; cloud-funded inference (AEGIS dùng provider của khách).

## 4. Thứ tự triển khai

F15 → F16 → (F17 song song F18) → F19 → F20. Mỗi phase spec tự chứa; plan implement (writing-plans) viết riêng sau khi spec được duyệt.


---

## 5. Lead review — quyết định & xử lý xung đột (2026-12-21, sau khi 6 spec hoàn tất)

> Mục này **normative**, ưu tiên cao hơn chi tiết cục bộ trong từng spec khi có xung đột.

### 5.1. Quyết định xử lý xung đột

| # | Xung đột | Quyết định |
|---|---|---|
| L1 | Hợp đồng route/MCP work item (F16 vs F19) | **F16 sở hữu**: 6 route `/api/v1/work-items...` + `GET /messages`; 4 MCP tool. F19 webhook gọi `workitem.Service.Create`; F18/F20 đọc bảng F16. |
| L2 | Tên cột snapshot (`blueprint_snapshot_id` F16 vs `definition_snapshot_id` F18) | **Canonical: `definition_snapshot_id`** (giá trị `fdef_*`, trỏ `factory_definitions.id`). Đã đổi toàn bộ 6 spec; `definition_snapshot_mismatch` là mã lỗi. |
| L3 | Đánh số load-bearing rules | Mỗi spec đề xuất cục bộ → chốt bảng chuẩn §5.3. |
| L4 | Gate self-approval | `PrincipalID = system:foreman`; người tạo work item (human) **được** tự trả lời gate; decision-auth vẫn chặn KindAgent. |
| L5 | Gate expiry | TTL 24h; hết hạn → **reissue** approval, vẫn `awaiting_gate` (không auto-deny, không auto-blocked). |
| L6 | `done` có reopen? | **Có** — follow-up mở lại `done → running` (giống Warp). `cancelled`/`failed` terminal. Bổ sung vào state machine anchor. |
| L7 | Stage groups | F16 **hỗ trợ inline nested scope** (OFS); chỉ `imports/extends` là defer. |
| L8 | `imports`/`extends` | Defer sang **F15b** (OFS SPEC §4.1: shared-component resolution là *optional runtime capability*; runtime MUST báo lỗi khi không resolve). F15 v1: validate shape → apply báo `E0410_IMPORT_UNRESOLVED`. Ghi rõ: muốn "100% spec coverage" hoàn chỉnh phải làm F15b. |
| L9 | `x-aegis` bổ sung ngoài anchor §3.2 | Chấp nhận: `alias`, `selfImprovement` (+ `regressionGate`), `scorerBudget`, `evaluation` (+ `practiceClone`), `evaluator`, `judge`, `judgeDefaults`, `metrics`, `budget`, `taskClass/complexity/reasoningLevel`, `isolation`, `egressBroker`, `router rules` (+ `tier`), `gates.*.x-aegis`, `onApprove/onChangesRequested`. Cho phép `x-aegis.budget` trên `automation.md` (F19 override). |
| L10 | F17 `profile` vs F15 `E0519` | Nới: `x-aegis.profile` được phép độc lập kể cả khi core `model/harness` có mặt; E0519 chỉ áp cho `engine`/`model` trùng core. |
| L11 | Router `type: prompt`/`complexity` | v1 **không gọi LLM classifier** — rơi về route default (`via: "default"`); classifier để F18+. |
| L12 | Grounding trong prompt F17 | v1 `Context["grounding"]` rỗng (tránh double-inject với append_context); follow-up. |
| L13 | Budget chain scorer/benchmark | `scorer.x-aegis.budget.maxUsdPerTask` → `factory.x-aegis.scorerBudget.maxUsdPerTask` → `factory.x-aegis.evaluation.scorerBudgetUsd` → env `AEGIS_SCORER_BUDGET_USD`; deploy luôn có default → `W0305_SCORER_BUDGET_DEFAULTED`; `SetLimit` trước khi gọi judge. |
| L14 | Judge routes | env `AEGIS_EVAL_JUDGE_ROUTES` + default route; judge là **gateway LLM call** (không sandbox); `runner/secrets/mcpServers` của scorer chỉ validate. |
| L15 | Benchmark bổ sung | Chấp nhận `benchmark_runs` (`brun_`), built-in scorer `__correctness__`, 2 route optional; `budget_usd` bắt buộc khi launch benchmark; **không** qua approval broker (dùng task budget). |
| L16 | `samplingRate` default | Theo OFS: 100; default scorer template của AEGIS ship 10% (giống Warp); khai báo tường minh thắng. |
| L17 | Capability scope (`factory.read`, `work_item.*`) | v1 **chưa enforce** — enforce principal workspace + PolicyGate R13; ghi follow-up + `deploy/aegis_permissions.yaml`. |
| L18 | `target_worker` | Map sang `start_stage` = stage đầu (document order) dùng worker đó; `foreman` → default start; không có → validate `automation_worker_no_stage`. |
| L19 | F20 self-improvement | Improvement run **không phải work item** (dispatch thẳng, budget `imp:`); default `mode=console_proposal`, `reviewerType=admins`; `console_proposal` qua approval broker `Action='factory.improvement'`; `definition_pr` qua F19 GitHub adapter; không auto-apply/merge; **F20 sở hữu `artifacts`** (các phase khác không tạo). |
| L20 | F20 bảng bổ sung | Chấp nhận `improvement_failures`, `factory_pull_requests`, `factory_pr_events`, `metrics_snapshots`, view `v_factory_task_spend`; prefix `pr_`, `ms_`. |

### 5.2. Bổ sung anchor sau review

- Bảng mới: `work_item_messages`, `decision_evidence` (F16); `worker_snapshots` (`wsnap_`), `worker_invocations` (`winv_`) (F17); `benchmark_runs` (`brun_`) (F18); `integration_replies` (F19); `artifacts`, `improvement_proposals`/`improvement_failures`, `factory_pull_requests`, `factory_pr_events`, `metrics_snapshots` (F20).
- Route mới: `GET /api/v1/work-items/{id}/messages` (F16); `GET /api/v1/workers` (F17); `POST /api/v1/factories/{id}/benchmarks/{suite}/tasks/promote` (F18); `GET /api/v1/factories/{id}/integrations/deliveries`, `POST /api/v1/automations/{id}/fire` (F19); các route metrics/improvements/artifacts (F20).
- Event mới: `work_item.message` (F16 — human touchpoint).
- Event mới: `work_item.findings` (AG-01 — mỗi phát hiện của một lần quét thành việc nào, hoặc vì sao bị bỏ).
- State: `done → running` (reopen bằng follow-up).
- Request field `start_stage` (tạo work item từ stage cụ thể).

### 5.3. Load-bearing rules chương trình — số chuẩn (thêm vào `load-bearing-rules.md` khi implement)

| Rule | Nội dung | Enforced by (đề xuất) |
|---|---|---|
| R16 | `factory_definitions` bất biến; mọi definition qua cùng validator trước apply; active pointer chỉ đổi trong tx sau validate | `tests/integration/factory_definition_immutability_test.go` |
| R17 | apply/rollback/sync definition chỉ human; agent không thể tự áp dụng definition | `tests/integration/factory_definition_authz_test.go` |
| R18 | `sha256` snapshot = canonical hash của `files`; apply cùng sha là no-op | `internal/factory/definition/hash_test.go` |
| R19 | Mọi `stage_runs` có `run_id`; mọi dispatch qua `queue.Enqueue` (không hệ run thứ hai) | `tests/integration/work_item_dispatch_single_path_test.go` |
| R20 | Mọi transition/gate decision có `decision_evidence` + audit; gate decision chỉ qua approval broker + human decision-auth | `tests/integration/work_item_gate_test.go` |
| R21 | Gate không cấp quyền merge; merge notification chỉ là tín hiệu | `tests/integration/work_item_flow_test.go` |
| R22 | Worker chỉ dispatch từ snapshot + engine matrix; readonly fail-closed sau router | (F17 test) |
| R23 | LLM judge chỉ tạo `scorer_results`; không đổi state run/decision; lỗi judge → `unknown` | (F18 test) |
| R24 | Mọi chi tiêu scorer/benchmark đi qua task budget `scor:` | (F18 test) |
| R25 | Scorer/benchmark phải spec-validate trước khi chạy | (F18 test) |
| R26 | Webhook chỉ xử lý sau verify chữ ký; thiếu/sai → 401/403 | `tests/authz/...` |
| R27 | Không code path nào từ self-improvement gọi apply/sync definition hay GitHub merge | (F20 test) |
| R28 | Mọi số tiền metrics lấy từ `task_budget` (nguồn duy nhất) | (F20 test) |
| R29 | Nội dung artifact chỉ phục vụ sau auth + workspace scope | (F20 test) |
| R30 | Khi `x-aegis.egressBroker.enabled=true`, container không nhận API key thật (chỉ nhận short-lived `AEGIS_WORKLOAD_TOKEN`) và `isolation` không bị downgrade âm thầm | (F17 test) |
| R31 | Khi `x-aegis.selfImprovement.regressionGate.enabled=true`, proposal fail benchmark/regression bị chặn mở PR/proposal (`regression_gate_failed`) | (F20 test) |
| R32 | Mọi outbound reply qua `internal/redact` và mọi tx ghi F19 set `application_name` + `aegis.authority_chain` với admission control cap | (F19 test) |
| R33 | 3-tier integrations (`org_connections` → `workspace_connections`): API/App/Factory không trả plaintext secret; non-admin không cấp được connection sang workspace khác | (F21 test) |
| R34 | Security Scan chạy với `profile: readonly`; `fix` tạo work item qua `workitem.Service.Create`; `ignore` bắt buộc `reason` + audit ledger | (F21 test) |
| R35 | Agent Mode presets (`chat|plan|build|auto`): `chat`/`plan` không ghi worktree; `auto` vẫn bắt buộc Approval Broker cho `destructive` (S4/S7) | (F21 test) |
| R36 | Safe Import/Clone & Restore: mọi automation từ import/clone mặc định `enabled=false` (`unpublished`); mọi DB restore phải chụp `pre_restore_safety` trước khi ghi đè; `principal_spend_limits = 0` chặn chi tiêu AI mới ngay lập tức | (F19/F20/F21 test) |

### 5.4. Follow-up (không chặn review)

- **F15b**: `imports/extends` resolution (git-hosted shared components; `warp/*` hosted components không có ngoài Warp).
- Enforce capability scope names (`factory.read`, `work_item.*`) trong authz permission config.
- LLM classifier cho router `type: prompt/complexity`; grounding injection vào prompt F17.
- Preview URL serving (F20.1) — v1 chỉ record; retention/GC snapshot; GitHub App thay token tĩnh; GitLab/Azure DevOps mở rộng F19+.
- Artifact blob local → shared storage/S3 cho HA; `x-aegis.selfImprovement`/`metrics` keys đã chốt tại F15/F20 registry.

