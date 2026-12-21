# AEGIS → Platform Software Factory — Phân tích định hướng theo Warp Factories

> **Loại:** Nghiên cứu chiến lược + kiến trúc đích
> **Ngày:** 2026-12-21
> **Nguồn:** docs.warp.dev — Factories, Blueprints, Factory as code, Measure & improve, Security, Orchestration, Factory MCP; Open Factory Spec v0.2.0 (MIT)
> **Trạng thái:** Phân tích. Chưa phải kế hoạch triển khai — các phase F15+ sẽ có spec/plan riêng.
> **Specs F15–F20:** docs/superpowers/specs/2026-12-21-aegis-software-factory-spec-index.md · **Tiến độ tổng thể:** docs/superpowers/specs/2026-12-22-aegis-software-factory-progress.md

---

## 0. TL;DR

**Warp định nghĩa "software factory" không phải một công cụ, mà là một hệ thống thường trực được định nghĩa bằng code:**

> một **work item** nhận từ nhiều nguồn → một **foreman** điều phối qua **blueprint** (stages + transitions + gates) → các **worker** (agent cấu hình model/harness/instructions/skills) thực thi trên **runner** cô lập → dừng ở **cổng người** → kết quả trả về nguồn → và **đo lường + tự cải thiện** (scorers, benchmarks, self-improvement PR) — tất cả **định nghĩa bằng code** trong git theo một spec mở.

AEGIS đã có phần khó nhất của một control plane: **governance** (approval broker, budget, audit hash-chain, capability token), **execution plane** (node-daemon, container envelope, engine matrix + ACP, interceptor matrix), **knowledge plane**, **automation F13**. Nhưng AEGIS đang thiếu **lớp "factory"**: work item, blueprint runtime, worker definitions, factory-as-code, evaluation loop, integration, metrics, artifacts, Factory MCP.

**Định hướng đề xuất:** AEGIS = **Platform Software Factory** — control plane đa tenant, self-hostable, headless, hạ tầng cho software factory (thay vì chỉ là "gateway cho agent run"). Nâng cấp từ *điều phối run* → *điều phối công việc*. Bổ sung **Factory Plane** nằm trên 3 plane hiện có. Có thể tương thích Open Factory Spec để nhập khẩu định nghĩa từ Warp.

---

## 1. Phương pháp & nguồn

- https://docs.warp.dev/llms.txt — overview
- https://docs.warp.dev/_llms-txt/factories.txt — toàn bộ doc set Factories (~113k dòng, ~130 trang)
- Các trang chính đã đọc: `/factories/`, `/factories/how-factories-work/`, `/factories/blueprints/`, `/factories/factory-as-code/`, `/factories/factory-agents/`, `/factories/measure-and-improve/` (+ `scorers`, `self-improvement`), `/factories/benchmarks/`, `/factories/automations/`, `/factories/factory-mcp/`, `/factories/artifacts/`, `/factories/security/`, `/factories/runners/`, `/factories/factory-api/`, `/platform/orchestration/`
- Open Factory Spec v0.2.0 — https://github.com/warpdotdev/open-factory-spec (README, cấu trúc thư mục, ví dụ blueprint)
- Đối chiếu hiện trạng: `docs/architecture/AEGIS_PLATFORM_ARCHITECTURE.md` (§1, §2, §13…), `docs/superpowers/specs/2026-09-09-aegis-f8-profile-b-design.md`, `docs/superpowers/specs/2026-09-15-aegis-f13-automations-design.md`, code `node-daemon/executors/sdlc.mjs`, `internal/`

---

## 2. Giải phẫu khái niệm "Software Factory" của Warp

### 2.1. Định nghĩa

> "Warp Factories is open, flexible infrastructure for building your own software factory. Define your workflows as code, connect them to your repositories and tools, and use evaluation and benchmarks to measure results and compare changes. Your factory assigns configured agents, called workers, to your team's development tasks."

> "A work item is one request the factory acts on… It keeps its identity from intake to handoff, however many workers contribute along the way."

Triết lý nền: *"The systems that build software should be engineered with the same rigor as the software they produce"* — tức factory **được version-control như source code**, review qua PR, đo bằng benchmark rồi mới đổi.

### 2.2. Các thành phần cấu thành

| # | Thành phần | Bản chất | Ghi chú thiết kế |
|---|---|---|---|
| 1 | **Work item** | Một yêu cầu cụ thể (issue, support thread, PR, scheduled job, MCP task) | Giữ **identity** từ intake → handoff xuyên nhiều worker/run. Có artifacts, nguồn, trạng thái. |
| 2 | **Foreman** | Worker điều phối top-level | Nhận request, gom inputs, chạy stage của mình, delegate stage cho worker khác, chuyển câu hỏi/đáp án cho người, chọn transition, trả kết quả. Có **handle** @-mention được trong Slack/Linear (trùng tên factory). |
| 3 | **Workers** | Agent được cấu hình (instructions, model, harness, skills, tools, MCP) | Mặc định: Foreman, Lifecycle worker, Researcher. Có thể tạo **custom worker**. Một worker chạy nhiều stage; stage cần công cụ khác / review độc lập thì tách worker. |
| 4 | **Blueprint** | Workflow khai báo trong `factory.yaml` | **Stages** (prompt/inputs/outputs), **transitions** (điều kiện văn xuôi, xét theo thứ tự, first match), **gates** (paused chờ người; phân biệt approve vs requested-changes), **stage groups**. Điều kiện viết bằng prose để agent phán đoán — "structured workflow with judgment". |
| 5 | **Factory definition as code** | Cây YAML + Markdown trong git | `factory.yaml` + `workers/<name>/worker.md` + `automations/` + `runners/` + `routers/` + `benchmarks/` + `scorers/` + `skills/` + `webhooks/` + `self-improvement/agent.md`. **Open Factory Spec v0.2.0** (MIT). Validate qua PR check (`warp/factory-config`), script CLI. Đổi definition chỉ áp cho **run mới**. |
| 6 | **Work sources** | Integrations + automations + webhooks + Factory MCP + Factory endpoints | Slack, Teams, GitHub, GitLab, Azure DevOps, Linear, Jira; webhook custom; automations cron/sự kiện có **filters** (mọi filter phải match; list rỗng không hạn chế); MCP; REST `POST /factory/{uid}/runs`. |
| 7 | **Execution** | Runners / environments / harnesses / credentials / networkPolicy | Runner sandbox (Linux/macOS/Windows; Warp-hosted hoặc self-hosted outbound-only; Docker/K8s/Direct). **Harness** = runtime agent (Warp Agent, Claude Code, Codex, Pi). Inference, execution host, data storage là 3 lựa chọn độc lập. |
| 8 | **Scorers** | LLM-as-a-judge, classification có score | Target worker / stage / cả task-tree; sample rate; pass threshold; classifications. Default 6 scorer: Code Quality, Efficiency, Task Compliance, Procedure Compliance, Verbosity, Stage Transition Compliance. |
| 9 | **Benchmarks** | So sánh cấu hình trên **cùng task cố định** | Task gắn commit SHA, "Correctness criteria", configurations (model/harness/runner/branch), repetitions, trials. |
| 10 | **Self-improvement** | Gom failure của scorer → **follow-up run** → **PR** đề xuất sửa app code **hoặc chính factory definition** | Ngưỡng mặc định: 25 distinct unreviewed failures hoặc 7 ngày; reviewerType admins/team/custom/none. Không tự áp dụng — thành PR review. |
| 11 | **Metrics** | Bảng đo hiệu quả factory | Spend (inference, compute, platform); Efficiency (cost per merged PR, PRs/$1K, agent-hours/PR); Productivity (PRs opened/shipped/abandoned, first-review wait, **cycle time DORA**, revert rate); Scorers pass rate; **Autonomy** (human touchpoints/merged PR); **Adoption**. |
| 12 | **Artifacts** | Plan, screenshot, recording, report, PR, issue | Uploaded explicitly; **preview URLs** mở service trong sandbox trước khi merge. |
| 13 | **Governance** | Control plane vs execution plane; networkPolicy; credentialStrategy; secret refs; ZDR | Gate/prompt **không** cấp quyền merge; quyền merge do repo + branch protection. Worker review là advisory. |

### 2.3. Bốn vòng lặp của factory

```
① INTAKE / ROUTING      source → automation filter → work item → foreman → stage transition
② EXECUTION             worker + harness + runner + repo + sandbox + skills + MCP
③ HUMAN                 gates (spec approval / câu hỏi / merge), kết quả trả về thread gốc
④ IMPROVEMENT           scorers → failures → self-improvement run → PR definition → benchmark → áp dụng
× GOVERNANCE             identities, secrets, networkPolicy, permissions, audit, ZDR
```

- Vòng ④ là **meta-loop** đáng chú ý nhất: factory **cải thiện chính định nghĩa của nó** qua PR review.
- Mỗi vòng có dữ liệu riêng: work item (①), run/stage_run (②), gate/approval (③), scorer_result/benchmark_trial (④).

### 2.4. Những quyết định thiết kế đáng học

1. **Workflow có cấu trúc + phán đoán**: transition là prose, agent chọn theo ngữ cảnh; nhưng vẫn có stage/gate/graph rõ ràng — không phải state machine cứng, cũng không phải prompt tự do.
2. **Factory là file trong repo**: sửa quy trình = PR, review, validate, benchmark; đổi definition chỉ ảnh hưởng run mới (run đang chạy giữ blueprint cũ).
3. **Evaluation là first-class**: scorer + benchmark + self-improvement + metrics (cost per merged PR, autonomy…). Đo ROI chứ không chỉ đo "agent xong chưa".
4. **Gate ≠ quyền merge**: gate/prompt chỉ guide; quyền merge vẫn ở repo + branch protection. Worker review là advisory.
5. **Work item identity** xuyên worker/run — không mất ngữ cảnh khi nhiều agent đóng góp.
6. **Foreman có handle hội thoại** (@factory) — người nhắn trong Slack/Linear như nói với một đồng nghiệp.
7. **Factory là đơn vị sở hữu** (repos, workers, automations, integrations) — không thêm "project" layer; grouping theo repo cùng ship.
8. **Factory MCP** cho phép agent local "continue a run locally, hand it back" — kết hợp local agent + cloud factory.
9. **Definition change only for new runs** — an toàn khi đổi quy trình giữa lúc nhiều work item đang chạy.
10. **"Sizing":** gom repo ship cùng nhau vào một factory; đừng chia cùng repo theo team/task — dùng custom worker + skills.

---

## 3. AEGIS hôm nay — tài sản và khoảng trống

### 3.1. Tài sản sẵn có

| Plane | Thành phần đã có |
|---|---|
| **Control** | Gateway Fiber; identity (OIDC Keycloak / dev mock); capability token + feature flags 2 tầng; lane router; fair-share scheduler (Asynq); budget engine (task budget, run accounting, cycle detector); **approval broker** (F5: TTL/escalation/routing/webhook, decision auth, authority chain); idempotency; **audit ledger hash-chain**; MCP server 8 tool; SSE hub; tunnel WSS; standby controller |
| **Execution** | node-daemon outbound WSS; **container-per-run envelope §11.2** (read-only rootfs, non-root, cap-drop, cgroups, pids); worktree lease NATS KV CAS; **engine matrix** (claude, codex, agy, qodercli, acp, mock, deepseek); **interceptor matrix** (wrapper/proxy/hook); **Profile A** Ops Runner; **Profile B** SDLC Factory (6 chặng: worktree → plan → blastRadius → code → test → pr); auth probe; secret scrubber; event buffer 200MB |
| **Knowledge** | MemoryProvider + 4 khoang (chat memory L0–L3, Skill Library, LLM-wiki, code-graph); Step 0 grounding dossier; auto-compound; redaction/provenance/decay |
| **Automation F13** | interval trigger; occurrence lock Redis; Postgres store; tick 1 phút trong gatewayd; routes CRUD/fire |
| **Quality** | load-bearing rules R1–R15 có test cưỡng chế; graph gate; boundary lint; policy gate R13 |

### 3.2. Đối chiếu concept-by-concept

Ký hiệu: ● có · ◐ một phần · ○ thiếu

| Khái niệm Warp | AEGIS hiện có | TT | Khoảng trống |
|---|---|---|---|
| Work item | task_id / run_id rời; RunStore; **không có** identity xuyên worker/run | ○ | Cần entity WorkItem + timeline + artifacts |
| Foreman | `sdlc.mjs` orchestrator viết cứng (6 chặng), không hội thoại, không có handle | ◐ | Cần vòng điều phối + hội thoại gắn work item |
| Blueprint stages | 6 chặng cứng trong `node-daemon/executors/sdlc.mjs` | ◐ | Cần stages khai báo trong definition |
| Transitions | if/else trong code | ○ | Cần transition điều kiện (predicate + LLM judgment), log quyết định vào audit |
| Gates | **approval broker F5** (TTL, escalation, routing, webhook, decision auth); plan gate cho P0/P1 | ● | Mạnh hơn Warp; cần nối gate ↔ stage/work item |
| Worker definitions | engine matrix + profile readonly + tool policy; không có instructions/skills/model per worker | ◐ | Cần `workers/<name>/worker.md` |
| Factory as code | `aegis_routing.yaml`, `aegis_permissions.yaml`, `aegis_interceptors.yaml`, engine matrix… rời rạc, không schema chung | ◐ | Cần `factory.yaml` + schema + validate + version snapshot |
| Skills | Knowledge plane §16.2 thiết kế Skill Library — **chưa code** | ◐ | Cần SKILL.md loading + gắn worker |
| Automations | F13 interval + occurrence lock; webhook/event chưa; Linear webhook Profile B | ◐ | Cần event/webhook trigger + filters + target stage |
| Integrations | Linear webhook; REST/SSE/webhook/MCP; console | ◐ | Cần GitHub/GitLab/Slack/Teams/Jira + trả kết quả về nguồn |
| Runners / environments | node-daemon + container envelope §11.2; worktree; lease | ● | Cần runner config per factory (setup commands, networkPolicy) |
| Harnesses | engine matrix 7 engine (claude, codex, agy, qodercli, acp, mock, deepseek) + auth probe | ● | Mạnh; cần model routing per worker |
| Model routing | chưa có (engine default) | ○ | Cần `routers/` + model per worker |
| Scorers | — | ○ | Mới hoàn toàn |
| Benchmarks | — | ○ | Mới hoàn toàn |
| Self-improvement | — | ○ | Mới hoàn toàn |
| Metrics (factory) | budget engine, audit ledger, Prometheus /metrics | ◐ | Cần metrics mức factory: cost/merged PR, cycle time, autonomy, adoption, pass rate |
| Artifacts | run events, event buffer, MinIO dự kiến | ◐ | Cần artifact model: plan, evidence, PR link, preview URL |
| Factory MCP | 8 tool mức run: aegis_dispatch/await/cancel/get_run/list_runs/approve/delegate/suspend | ◐ | Cần tool mức work item/factory |
| Factory endpoints | REST dispatch `/api/v1/runs`… | ◐ | Cần `/api/v1/factories/{id}/work-items` |
| Multi-tenant | workspace + capability token + feature flags | ● | (mạnh hơn Warp) |
| Network policy | container envelope; env allowlist; chưa networkPolicy theo factory | ◐ | Cần networkPolicy trong definition |
| Audit | ledger hash-chain append-only | ● | (mạnh hơn Warp) |
| Parent/child orchestration | chưa thấy (chỉ delegation attenuation) | ○ | Cần fan-out (1 cấp) nếu muốn review swarm |

### 3.3. Điểm AEGIS đã hơn Warp (giữ nguyên, đừng đánh mất)

1. **Enterprise governance**: capability token + feature flags 2 tầng; approval decision auth (agent không tự duyệt, cấm self-approval); **audit hash-chain**; budget + fair-share lane + standby.
2. **Multi-tenant**: workspace, per-dept budget, routing approver theo workspace.
3. **Self-host toàn phần**: Go gateway + node-daemon + Postgres/NATS/Redis, headless REST+SSE+Webhook+MCP — không phụ thuộc SaaS.
4. **Engine/interceptor matrix + ACP**: harness-agnostic hơn (Warp: 4 harness), wrapper/proxy/hook theo capability engine.
5. **Container envelope cưỡng chế** (§11.2) + secret scrubber + tool policy readonly.
6. **Knowledge plane** (memory vaults, grounding, decay) — Warp không có khái niệm tương đương.
7. **Load-bearing rules** + test cưỡng chế.

### 3.4. Bảy khoảng trống cốt lõi

1. **Work item** — không có thực thể công việc xuyên run/worker.
2. **Blueprint runtime + foreman** — quy trình đang hard-code, không khai báo, không có vòng điều phối hội thoại.
3. **Worker definitions / skills / model router** — chưa có.
4. **Factory-as-code** — chưa có definition format chung, validate, snapshot version.
5. **Evaluation loop** — scorers, benchmarks, self-improvement: chưa có.
6. **Integrations / automations đầy đủ** — nguồn ngoài + trigger event/webhook + filter.
7. **Metrics / artifacts / preview / Factory MCP surface**.

---

## 4. Định hướng: AEGIS = Platform Software Factory

### 4.1. Định vị

> **AEGIS Platform Software Factory** — control plane cho software factory: nhận work item từ mọi nguồn, chạy theo blueprint định nghĩa bằng code, thực thi bằng mọi harness trên node của doanh nghiệp, có governance (approval/budget/audit/capability), đo lường và tự cải thiện.

Khác Warp: Warp là **SaaS ADE** (terminal/desktop + cloud). AEGIS là **hạ tầng ở VPC của tổ chức**, headless, đa tenant, policy-first — *"Warp Factories cho team; AEGIS cho doanh nghiệp"*.

### 4.2. Nguyên tắc thiết kế

1. **Definition-as-code là hợp đồng gốc**: 1 factory = 1 definition (git hoặc managed snapshot) + version; đổi definition chỉ ảnh hưởng run mới.
2. **Work item là đơn vị quản trị**, không phải run — mọi run/stage gắn work item.
3. **Deterministic where it matters, judgment where it helps**: gate/quyết định tiền tệ luôn qua approval broker + audit; transition có thể dùng LLM nhưng phải ghi bằng chứng quyết định (decision evidence) vào audit.
4. **Mọi thứ là capability**: worker, model, tool, budget đều đi qua capability token + policy gate (R13).
5. **Đo lường mặc định**: budget đã có → nối thành metrics mức factory (cost/merged PR, autonomy…).
6. **Governance là lợi thế cạnh tranh**, không copy Warp mà giữ và gắn vào blueprint.
7. **Open spec compatibility**: implement subset Open Factory Spec để import/bổ sung định nghĩa Warp.

### 4.3. Kiến trúc đích — thêm **Factory Plane** trên 3 plane hiện có

```
┌──────────────────────────── FACTORY PLANE (mới) ─────────────────────────────┐
│  Factory Definition (factory.yaml + workers/ stages/ skills/ scorers/ …)     │
│  Definition loader + validator + version snapshot                             │
│  Work Item service  (work_items, work_item_events, stage_runs, artifacts)     │
│  Blueprint runtime  (stages → transitions → gates → next)                     │
│  Foreman loop       (điều phối: dispatch worker, thu output, chọn transition)  │
│  Evaluation         (scorers, benchmarks, self-improvement)                    │
│  Integrations       (GitHub, GitLab, Linear, Slack, Teams, Jira, webhook)      │
└───────────────────────────────────────────────────────────────────────────────┘
            │  dùng nguyên các hợp đồng hiện có  │
   Control plane (gateway, queue, budget, approval, capability, audit, MCP)
   Execution plane (node-daemon, container envelope, engine matrix, interceptor)
   Knowledge plane (memory vaults, grounding, skill library)
```

### 4.4. Thực thể dữ liệu đề xuất (migration mới)

| Bảng | Cột chính |
|---|---|
| `factories` | id, workspace_id, name, alias, definition_id (active), created_by, created_at |
| `factory_definitions` | id, factory_id, commit_sha/ref, yaml, sha256, validated_at, applied_at |
| `work_items` | id, factory_id, source, source_ref, title, body, state, current_stage, blueprint_snapshot_id, budget, created_at, updated_at |
| `work_item_events` | id, work_item_id, ts, type, payload |
| `stage_runs` | id, work_item_id, stage, worker, run_id, attempt, state, outputs |
| `gate_decisions` | id, work_item_id, stage, approval_id, decision, decided_by, reason |
| `scorer_results` | id, run_id, work_item_id, scorer, classification, score, passed |
| `benchmark_suites` / `benchmark_tasks` / `benchmark_trials` | suite, task (pinned sha), configuration, repeat, trial result |
| `artifacts` | id, work_item_id, kind, url, meta |
| `automations` (đã có 0015) | mở rộng: trigger_kind event/webhook + filters + target |

### 4.5. Luồng một work item (sequence đích)

```
source (GitHub issue / Slack / Linear / webhook / Factory MCP / Factory API)
  → automation filter match → create WorkItem (state=queued, snapshot blueprint)
  → Foreman loop:
       stage = blueprint.start
       while stage:
         dispatch worker(stage) qua DispatchTask (queue, capability, budget)
         collect stage outputs → stage_run
         evaluate transitions theo thứ tự (first match; decision evidence → audit)
         nếu gate: approval broker → pending (TTL/escalation/webhook) → approved | changes_requested
         stage = next
       handoff: PR mở, evidence, notify source thread
  → WorkItem done khi merge notification / xác nhận
```

### 4.6. Ánh xạ từng thành phần Warp → module AEGIS đề xuất

| Warp | AEGIS |
|---|---|
| Factory definition files | `internal/factory` + `factory.yaml` schema + CLI `aegis factory validate` |
| Foreman | `internal/factory/foreman` + một lane/worker conversation gắn work item |
| Blueprint stages/transitions/gates | `internal/factory/blueprint` (Go state machine) + approval broker |
| Workers | `workers/<name>/worker.md` → engine matrix + model + skills + tool policy profile + budget |
| Skills | Skill Library (Knowledge plane) + SKILL.md |
| Automations / integrations | mở rộng F13 + adapter GitHub/Linear/Slack; filters; target |
| Runners | node-daemon + registry runner label; setup commands; networkPolicy |
| Scorers | `internal/factory/scorers` (LLM judge) |
| Benchmarks | `internal/factory/benchmarks` (task pinned sha) |
| Self-improvement | `internal/factory/selfimprove` → PR definition |
| Metrics dashboard | extension console + metrics |
| Factory MCP | mở rộng MCP registry: work item tool |
| Factory endpoints | REST `/api/v1/factories/{id}/work-items` |

---

## 5. Lộ trình đề xuất (F15–F20)

| Phase | Nội dung | Deliverable kiểm chứng được | Size | Phụ thuộc |
|---|---|---|---|---|
| **F15** | Factory Definition as Code v1: schema (factory.yaml + workers/ + stages/ + automations/ + scorers/ + benchmarks/), loader, validator, CLI; definition snapshot + version; PR check | `aegis factory validate`; schema test; snapshot stored | ~1–1.5 tuần | — |
| **F16** | Work Item + Blueprint runtime: bảng work_items/work_item_events/stage_runs; blueprint evaluator; foreman loop; gates nối approval broker | 1 work item chạy hết blueprint; audit evidence | ~2 tuần | F15 |
| **F17** | Worker definitions + skills + model router: worker.md → engine/model/skills/tool profile/budget; SKILL.md loading; routers | worker config; skill test | ~1 tuần | F15 |
| **F18** | Scorers + Benchmarks: LLM judge, sample rate, pass threshold; benchmark suite task gắn SHA; repeated trials | scorer_result; benchmark_trial; báo cáo | ~1.5–2 tuần | F16 |
| **F19** | Integrations + Automations: GitHub (webhook/App), Linear (đã có webhook), Slack; filter; event trigger; Factory endpoints; Factory MCP work-item tool | adapter + filter test | ~2 tuần | F16 |
| **F20** | Self-improvement + Metrics + Artifacts/preview: gom failures → PR definition; dashboard (cost/merged PR, cycle time, autonomy, pass rate, adoption); artifact + preview URL | improvement run; dashboard | ~2 tuần | F18, F19 |

**Quick wins trước F15 (không cần chờ):**

- Đặt tên lại và tài liệu hoá Profile B là "factory blueprint v0"; `sdlc.mjs` 6 chặng được trích thành `stages/*.md` + blueprint file (lát cắt đầu của F15/F16).
- Thêm bảng `work_items` tối thiểu + nối Linear webhook hiện có tạo WorkItem thay vì chỉ dispatch `aegis_dispatch` (lát cắt đầu của F16).
- Mở rộng MCP: thêm tool work-item-level (aegis_work_item_create/get/hand_back).
- Ghi `decision evidence` vào audit cho mọi transition chọn bởi LLM (nền tảng cho F16).

---

## 6. Những gì KHÔNG nên copy từ Warp

- **Desktop terminal / IDE / editor / browser / Design Mode**: AEGIS là headless control plane; UI chỉ là console mỏng.
- **Transition chỉ có prose, không lưu bằng chứng**: trong môi trường được kiểm toán, mỗi quyết định chọn stage phải để lại evidence (input → output → decision).
- **SaaS-only / hosted-only**: AEGIS self-host trong VPC; execution plane đã mạnh hơn (node-daemon + container envelope).
- **Bỏ mặc eval loop tốn token không budget**: scorers/benchmark phải đi qua budget + capability.
- **Worker review advisory không có kênh cưỡng chế**: AEGIS giữ approval broker + decision auth; merge vẫn thuộc repo (giống Warp cũng nói vậy).

---

## 7. Câu hỏi mở cần chốt trước khi viết spec F15

1. **Tương thích Open Factory Spec**: implement 100% hay subset (blueprint + workers + automations + scorers/benchmarks)? Có cho vendor extension?
2. **Foreman**: một agent-worker hội thoại (như Warp) hay state machine Go thuần + LLM judge cho transition? (Đề xuất: state machine deterministic trước, LLM judging bật sau.)
3. **Definition lưu ở đâu**: GitHub repo của tổ chức (như Warp) hay AEGIS DB-managed snapshot? (Đề xuất: hỗ trợ Git-backed + managed.)
4. **LLM judge**: dùng model nào, qua gateway/provider nào, budget ra sao?
5. **Multi-tenant factory**: 1 factory thuộc 1 workspace? Capability scoping.
6. **Self-improvement**: mở PR thật vào definition repo, hay chỉ proposal trong console? (Đề xuất: proposal + approval → PR.)
7. **Runners**: reuse node-daemon là runner; cần runner label/setup command/networkPolicy per factory?
8. **Phạm vi F16**: có cần stage groups (nested) chưa, hay flat trước?

---

## 8. Kết luận

- **Warp Software Factory** = *hệ thống agents + workflows + triggers + runners + governance + evaluation, định nghĩa bằng code*. Cái mới không nằm ở agent, mà ở **blueprint khai báo**, **work item identity**, **evaluation loop** và **definition-as-code**.
- **AEGIS đã có phần khó nhất**: governance, execution, knowledge. Thiếu **lớp factory** — 7 khoảng trống ở §3.4.
- **Định hướng**: thêm **Factory Plane** (definition, work item, blueprint runtime, evaluation, integrations, metrics) lên trên 3 plane hiện có; giữ lợi thế governance; tương thích Open Factory Spec để import định nghĩa.
- **Thứ tự**: F15 Factory Definition as Code → F16 Work Item + Blueprint runtime → F17 Workers/skills/router → F18 Scorers/Benchmarks → F19 Integrations/Automations → F20 Self-improvement/Metrics.

---

## Nguồn

- https://docs.warp.dev/
- https://docs.warp.dev/factories/
- https://docs.warp.dev/factories/how-factories-work/
- https://docs.warp.dev/factories/blueprints/
- https://docs.warp.dev/factories/factory-as-code/
- https://docs.warp.dev/factories/factory-agents/
- https://docs.warp.dev/factories/measure-and-improve/
- https://docs.warp.dev/factories/measure-and-improve/scorers/
- https://docs.warp.dev/factories/measure-and-improve/self-improvement/
- https://docs.warp.dev/factories/benchmarks/
- https://docs.warp.dev/factories/automations/
- https://docs.warp.dev/factories/factory-mcp/
- https://docs.warp.dev/factories/artifacts/
- https://docs.warp.dev/factories/security/
- https://docs.warp.dev/factories/runners/
- https://docs.warp.dev/factories/factory-api/
- https://docs.warp.dev/platform/orchestration/
- https://github.com/warpdotdev/open-factory-spec
- https://github.com/warpdotdev/warp-factory-examples
