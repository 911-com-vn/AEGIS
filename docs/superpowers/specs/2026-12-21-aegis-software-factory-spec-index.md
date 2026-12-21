# AEGIS Software Factory — Spec Index & Shared Contracts (F15–F20)

> **Ngày:** 2026-12-21
> **Trạng thái:** Decisions locked (user, 2026-12-21). Đây là contract anchor cho 6 spec F15–F20.
> **Direction doc:** docs/architecture/aegis-software-factory-direction.md
> **Concept nguồn:** docs.warp.dev Factories; Open Factory Spec v0.2.0 (github.com/warpdotdev/open-factory-spec)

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
| F20 | `docs/superpowers/specs/2026-12-21-aegis-f20-self-improvement-metrics-design.md` | Self-improvement + metrics + artifacts/preview | `0021_self_improvement.sql` | F18, F19 |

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

Hiện có (giữ nguyên): `aegis_dispatch`, `aegis_await`, `aegis_cancel`, `aegis_get_run`, `aegis_list_runs`, `aegis_approve`, `aegis_delegate`, `aegis_suspend`.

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

