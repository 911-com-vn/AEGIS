# F16 — Work Item + Blueprint Runtime + Foreman + Gates

> **Ngày:** 2026-12-21 · **Phase:** F16 · **Phụ thuộc:** F15 · **Migration:** `0017_work_items.sql` · **Trạng thái:** Draft for review.
> **Contract anchor:** [`2026-12-21-aegis-software-factory-spec-index.md`](./2026-12-21-aegis-software-factory-spec-index.md) §3.3–3.10 (normative). Direction: [`aegis-software-factory-direction.md`](../../architecture/aegis-software-factory-direction.md). Chuẩn: Open Factory Spec v0.2.0 (`SPEC.md` §5.3, `schemas/factory.schema.json#/$defs/blueprint*`), docs.warp.dev Factories/Blueprints/Gates/Factory MCP. Plan implement viết riêng sau khi duyệt.

> **Spec-Rev:** 8 · **Impl-Rev:** 8 · **Pending Deltas:** không còn.
>
> **F16-Δ10 (ghim node, 2026-12-26):** các run stage của một work item đi đến cùng một node, là node giữ bản clone (`work_item_nodes`, migration `0033`). Node offline thì chờ; node không chạy được bước đó thì work item `blocked` với `node_incapable`. Xem [thiết kế](2026-12-26-aegis-parallel-stages-design.md) mục 2.
>
> **F16-Δ9 (mẫu và chạy thử, 2026-12-26):** `GET /api/v1/factory-templates` liệt kê ba mẫu nhúng sẵn (`spec-implement-review`, `bug-fix`, `issue-triage`). `POST /api/v1/factories` nhận `template` và `repository` (`owner/name`) thay cho `definition`, chỉ với `source: managed`. `POST /api/v1/factories/:id/dry-run` trả từng bước của bản định nghĩa đang dùng với worker, engine, model, nhãn node, cổng và cạnh, cùng cảnh báo khi không node đang online nào đáp ứng; không gửi run, không ghi snapshot, không cấp token. Model và nhãn có thể đổi khi chạy thật nếu router phụ thuộc nội dung work item.
>
> **F16-Δ8 (rẽ nhánh theo dữ liệu, 2026-12-26):** cạnh có điều kiện nhận `x-aegis.if: {output: <khóa>, equals|gte|lte: <giá trị>}`, xét trên `outputs` của bước vừa xong theo thứ tự cạnh. Cạnh đúng đầu tiên được đi mà không gọi foreman (`evidence.method = data`), trừ khi một điều kiện đứng trước chưa quyết được (thiếu khóa hoặc sai kiểu). Điều kiện sai thì cạnh đó bị loại, kể cả khỏi lựa chọn của foreman; loại hết thì hỏi người. Muốn không bao giờ gọi foreman thì mọi cạnh đều phải có `if`. Cạnh của `start` không được có `if`. `x-aegis.maxEntries` (1–10) trên bước hạ giới hạn số run của bước đó. `outputs` do agent viết nên điều kiện chỉ đáng tin bằng agent; cổng duyệt không đọc `outputs`. Migration `0030`.
>
> **F16-Δ7 (cổng trên nhóm bước, 2026-12-26):** khi nhóm xong, gateway ghi một stage run `completed` mang đầu ra của bước cuối (`purpose=group_review`, không có agent chạy) và xét `gates` của nhóm trên đó. Bị từ chối mà không có `onChangesRequested` thì chạy lại cả nhóm, theo giới hạn của Δ1.
>
> **F16-Δ6 (mã nguồn, 2026-12-25):** gateway gửi `context.workspace` (work item, repo, commit, `setupCommands` của runner). Repo là `source_ref.repo` nếu factory có khai, không thì repo đầu tiên; work item không chọn được repo ngoài danh sách. Node clone repo từ bản đã có dưới `--workspace-mount` (`<mount>/<owner>/<name>`, `<mount>/<name>`, hoặc chính mount nếu `origin` khớp) vào `.aegis-workitems-<mount>/<wi>/<name>` cạnh mount (đổi bằng `AEGIS_WORKITEM_DIR`); các run của cùng work item dùng chung. Không tìm thấy repo hoặc mount chỉ đọc thì dùng mount chung và ghi `run.note`. `setupCommands` chạy trong container, một lần cho mỗi bản clone, không nhận credential của run; engine chạy trên host thì bỏ qua và ghi `run.note`.
>
> **Chưa làm:** `networkPolicy` chưa được áp dụng (cần lớp chặn egress ngoài tiến trình agent); `dockerImage` của runner chưa được dùng; bản clone không tự dọn; node không tự tải repo chưa có sẵn.
>
> **F16-Δ5 (độ bền, 2026-12-25):** run của stage bị lỗi được chạy lại tối đa 2 lần cho mỗi chuỗi lỗi liên tiếp (sự kiện `stage.retry`); run bị huỷ hoặc không gửi được thì không chạy lại. Một stage nhận tối đa 10 run, quá thì work item `blocked (stage_entry_limit)`. Quá `AEGIS_STAGE_TIMEOUT` thì huỷ agent rồi chặn. Stage run được ghi (`queued`) và commit trước khi đưa vào hàng đợi; run đã commit mà quá 1 phút chưa đánh dấu gửi thì bị huỷ (`dispatch_lost`) và chạy lại. Run của foreman không theo quy tắc chạy lại này.
>
> **F16-Δ1 (từ chối duyệt, thay §5.4/§5.5):** gate bị từ chối thì không duyệt gate kế và không đi theo cạnh `to`. Có `x-aegis.onChangesRequested` thì theo đích đó; không có thì chạy lại chính stage kèm lý do (`attempt+1`), tối đa 2 lần, sau đó `awaiting_human`.
> **F16-Δ2 (follow-up / hand-back):** candidates của foreman gồm chạy lại stage hiện tại và các cạnh `to` của nó.
> **F16-Δ3 (ngữ cảnh):** prompt của stage và foreman nhận kết quả stage trước, quyết định gate kèm lý do và hội thoại, mỗi mục một dòng JSON, tối đa 16 KiB, đánh dấu là dữ liệu không tin cậy.
> **F16-Δ4 (migration `0028`):** `stage_runs.subject_stage_run_id` cho foreman turn; branch claim theo work item, lưu trong Postgres. Foreman turn không đổi `current_stage`.

## 1. Mục tiêu và phạm vi

**Mục tiêu.** Biến `blueprint` trong `factory.yaml` thành runtime: một **work item** giữ identity từ intake đến handoff; **foreman** điều phối **stage** qua hệ run hiện có; **transition** prose đánh giá theo thứ tự (first match) kèm **decision evidence**; **gate** dừng ở approval broker F5; người trao đổi với foreman qua conversation; follow-up / hand-back / merge notification / cancel khép vòng đời.

**In scope:** 6 bảng (§4); blueprint runtime cho inline graph OFS v0.2.0 (`worker`, `start.to`, leaf stage `worker/prompt/inputs/outputs/gates/to`, `to` string hoặc `[{stage,when}]`, **inline nested scope**); foreman driver + foreman turn (D2); deterministic fast-path + `dev_*`; gates ↔ approval broker; 6 route canonical + 1 route bổ sung; 4 MCP tool; follow-up; hand-back; merge-notification seam; cancel; idempotency; concurrent tick; audit/budget/capability coupling.
**Out of scope / defer:** F17 (worker config, skills, router, session — F16 chỉ gọi seam `worker.Resolver`); F18 scorers/benchmarks; F19 integrations/automations/webhook adapters; F20 artifacts/metrics/self-improvement; `blueprint.extends`/imports (F15 v1 từ chối); gate mở giữa lúc stage đang chạy (F16 đánh giá khi stage kết thúc); artifacts/preview; sub-work-item; nhiều factory/work item.

**Bất biến:** (1) mọi `stage_runs` có `run_id`, mọi dispatch qua `queue.Enqueue` (`DispatchTask`) — không hệ run thứ hai; (2) 1 work item = 1 `budget_task_id` (`tsk_`), mọi stage run + foreman turn dùng chung; (3) `definition_snapshot_id` pin lúc tạo; (4) gate không cấp quyền merge; mọi quyết định gate qua approval broker + decision-auth; (5) mọi route sau auth (R1), MCP tool qua `PolicyGate` (R13), mọi decision có evidence + audit.

## 2. Quyết định thiết kế

| ID | Quyết định | Hệ quả |
|---|---|---|
| **F16-D1** | Work item là aggregate root; state chỉ đổi trong `internal/factory/workitem` bằng 1 transaction khoá row (`SELECT ... FOR UPDATE`). HTTP/MCP/tick/hook cùng gọi service | một nguồn sự thật; tick/hook đồng thời an toàn |
| **F16-D2** | **Foreman loop = durable driver (Go) + foreman turn (agent)**: khi cần phán đoán prose, driver dispatch `stage_run.kind=foreman_turn` (worker `foreman`) qua `queue.Enqueue` như mọi run | D2: foreman vẫn là worker `workerRole: foreman`; không thêm execution path |
| **F16-D3** | **Deterministic fast-path trước LLM**: `to` string; gate `when` vắng; gate có `x-aegis.onApprove/onChangesRequested`; entry string. Còn lại → foreman turn | tiết kiệm budget; test ổn định |
| **F16-D4** | **Decision evidence first-class**: mọi entry/gate/transition ghi `decision_evidence` (`dev_*`) + `work_item_events.decision_id`; deterministic cũng ghi (`method=deterministic`) | giải trình; F18/F20 query được |
| **F16-D5** | **Gate = approval broker**: `Action="factory.gate"`, `TaskID="wi:"+id`, `RiskClass="write.shared"`, `PrincipalID="system:foreman"`, `RunID` rỗng. Mọi quyết định qua `POST /api/v1/approvals/{id}/decision` | kế thừa TTL/escalation/routing/decision-auth; không route gate riêng để không bypass |
| **F16-D6** | **Gate không tự approve, không tự chết**: approval hết hạn/auto-deny ⇒ `gate_decisions.decision=expired` + **reissue** approval mới, vẫn `awaiting_gate` | "gate chờ mãi"; chỉ người trả lời hoặc cancel mới rời gate |
| **F16-D7** | **Snapshot bất biến**: pin `definition_snapshot_id`; compile từ `snapshot.files` qua `definition.Parse` (giữ thứ tự gate), không đọc active definition | D3: đổi definition không reroute item cũ |
| **F16-D8** | **Envelope** `aegis-output` (stage) + `aegis-decision` (foreman), fenced JSON; parse → `stage_runs.output_json`; thiếu → fallback text | evaluator có dữ liệu cấu trúc, vẫn nhận prose |
| **F16-D9** | **Inline nested scope support** (OFS §5.3); `extends`/imported scope defer | D1 100%; xem Q1 |
| **F16-D10** | **Idempotency ở DB**: unique `(factory_id, idempotency_key)`; claim terminal `UPDATE ... WHERE state IN (queued,running)`; gate unique `(stage_run_id, gate, attempt)`; 1 live stage_run/work item | webhook/retry/tick trùng không nhân đôi side effect |
| **F16-D11** | **LLM fail-closed**: envelope sai/không khớp candidate → retry 1 lần → `blocked`/`failed`; không đoán bừa | tránh silent wrong transition |
| **F16-D12** | **Blueprint-less factory vẫn chạy**: synthesize blueprint 1 stage `respond` (worker `foreman`) → `end` | D1: `blueprint` optional theo OFS |

**Map field-by-field OFS v0.2.0 → F16**

| OFS (`factory.yaml` → `blueprint`) | F16 dùng thế nào |
|---|---|
| `blueprint.worker` | root worker; phải resolve ra worker `workerRole: foreman` (F15 validate); F16 đọc foreman name từ snapshot |
| `blueprint.start.to` (string hoặc `[{stage,when}]`) | entry selection theo thứ tự, first match; string → fast-path; array → foreman turn `purpose=entry`; không bao giờ `end` |
| `stages.<name>.worker` | `stage_runs.worker` → F17 resolver |
| `stages.<name>.prompt` (string hoặc `{file}`) | resolve file từ snapshot → `StageSpec.Prompt`; F17 ghép prompt cuối |
| `stages.<name>.inputs` / `.outputs` | vào prompt context + `StageSpec`; outputs là tiêu chí evaluator + envelope contract |
| `stages.<name>.gates.<gate>.{when,prompt,outputs}` | §5.4: `when` vắng → mở ngay; có → foreman turn; `prompt`/`outputs` → approval payload + message |
| `stages.<name>.to` (string hoặc array `{stage,when}`) | §5.5: string deterministic; array → foreman turn first match; `end` kết thúc scope |
| nested `stages.<name>.start` + `.stages` | inline nested scope §5.6 (`scope_stack`); không tạo stage_run cho group |
| `displayName` / `description` | chỉ hiển thị, lưu snapshot, không tác động runtime |
| `extends`/`params`/`staffing`/`workers`/`gateOverrides` | defer: F15 v1 reject; F16 không hỗ trợ |
| `^x-` trên object | F16 **thêm duy nhất** `gates.<gate>.x-aegis.onApprove` / `.onChangesRequested` (stage sibling hoặc `"end"`; F15 validate shape + registry, F16 validate target khi compile). `stages.<name>.x-aegis.taskClass/complexity` (F15/F17) F16 không diễn giải, chỉ pass `TaskClass` cho `StageRequest` |

## 3. State machine và event timeline

`queued → running ↔ awaiting_gate | awaiting_human → running → done | cancelled | failed`; `blocked` = nhánh chờ người (budget/quota/lỗi).

| From | Trigger | To | Event(s) |
|---|---|---|---|
| — | create | `queued` | `work_item.created` |
| `queued` | driver claim | `running` | `work_item.transition` + `work_item.started` |
| `running` | gate mở | `awaiting_gate` | `work_item.transition` + `gate.opened` |
| `awaiting_gate` | người quyết định | `running` | `gate.decided` + `work_item.transition` |
| `awaiting_gate` | approval expired / auto-deny | `awaiting_gate` | `gate.decided` (expired, actor=system) + `gate.opened` (gate_id mới) |
| `running` | foreman ask / no edge match | `awaiting_human` | `work_item.transition` + `work_item.message` (role=foreman, kind=question) |
| `awaiting_human` | followup | `running` | `work_item.message` (actor human) + `work_item.transition` |
| `running` | stage fail / enqueue / budget / timeout | `blocked` | `stage.failed` (nếu có) + `work_item.transition` (reason) |
| `blocked` | followup / hand-back | `running` | `work_item.message` / `work_item.handoff` + `work_item.transition` |
| `running` | transition → `end` | `done` | `work_item.transition` + `work_item.handoff` (nếu có PR) + `work_item.completed` |
| non-terminal | merge notification | `done` | `work_item.completed` (reason=`merge_notified`) |
| non-terminal | cancel | `cancelled` | `work_item.cancelled` |
| `running` | lỗi không khắc phục | `failed` | `work_item.transition` + `work_item.failed` |
| `done` | followup | `running` | `work_item.message` + `work_item.transition` (reopen) |

**Events.** Canonical (anchor §3.5): `work_item.created`, `work_item.started`, `stage.started`, `stage.completed`, `stage.failed`, `gate.opened`, `gate.decided`, `work_item.transition`, `work_item.handoff`, `work_item.completed`, `work_item.cancelled`, `work_item.failed`. **Bổ sung F16:** `work_item.message` (mỗi message hội thoại; F20 đếm human touchpoint từ đây).

| Event | payload chính |
|---|---|
| `work_item.created` | `{factory_id, definition_snapshot_id, source, source_ref}` |
| `work_item.transition` | `{from_state, to_state, reason, stage, decision_id?}` — **mọi** lần đổi state/stage |
| `stage.started` | `{stage_run_id, stage, worker, run_id, attempt}` (chỉ leaf; foreman_turn chỉ ghi `stage_runs`, không phát `stage.*`) |
| `stage.completed` | `{stage_run_id, run_id, worker, summary, output_keys, pr_url?, branch?}` |
| `stage.failed` | `{stage_run_id, run_id, error_code, error_message}` |
| `gate.opened` | `{gate_id, gate, stage, stage_run_id, approval_id, attempt}` |
| `gate.decided` | `{gate_id, gate, stage, stage_run_id, approval_id, decision, decision_by?, reason?}` |
| `work_item.message` | `{message_id, role, message_kind, actor_type}` |
| `work_item.findings` | `{commit, findings: [{title, proposal_id?, work_item_id?, waiting?, dropped?}]}` (AG-01, AG-02; do gateway ghi sau khi một lần quét xong) |
| `work_item.handoff` | `{direction: "to_factory"\|"to_human", branch?, pr_url?, note?}` |
| `work_item.completed` | `{reason: "blueprint_end"\|"merge_notified"\|"confirm", pr_url?, merge_commit_sha?}` |
| `work_item.cancelled` / `work_item.failed` | `{reason?, cancelled_by}` / `{code, message}` |

`actor_type ∈ {human, agent, foreman, system, source}` + `actor_id` là cột riêng của `work_item_events` (không stamp trùng trong payload). Quy ước F20: human touchpoint = `work_item.message` (actor_type=human) + `gate.decided` (actor_type=human); **không** đếm `work_item.transition`/`work_item.started`.

## 4. Mô hình dữ liệu — `db/migrations/0017_work_items.sql`

Up-only, một transaction, tự đủ; **không** FK cứng sang bảng F15 (`factory_id`, `definition_snapshot_id` là TEXT tham chiếu mềm, service tự xác minh). FK nội bộ 0017 dùng `ON DELETE RESTRICT`. Prefix anchor: `wi_`, `stgr_`, `gate_`, `dev_`; `run_`, `tsk_`, `apr_` tái dùng hệ hiện có.

~~~sql
CREATE TABLE IF NOT EXISTS work_items (
  id TEXT PRIMARY KEY, factory_id TEXT NOT NULL, workspace_id TEXT NOT NULL,
  definition_snapshot_id TEXT NOT NULL,                    -- fdef_<ulid> pin lúc tạo
  source TEXT NOT NULL,                                   -- api|mcp|github|linear|slack|webhook|automation|cron|self_improvement|benchmark
  source_ref JSONB NOT NULL DEFAULT '{}', idempotency_key TEXT,
  title TEXT NOT NULL, body TEXT NOT NULL,
  state TEXT NOT NULL CHECK (state IN ('queued','running','awaiting_gate','awaiting_human','blocked','done','cancelled','failed')),
  current_stage TEXT, current_scope JSONB NOT NULL DEFAULT '[]',   -- scope path root→parent
  state_version BIGINT NOT NULL DEFAULT 0, active_stage_run_id TEXT,
  budget_task_id TEXT NOT NULL, budget_limit_tenths BIGINT NOT NULL DEFAULT 0,
  result JSONB NOT NULL DEFAULT '{}',                      -- {pr_url?, branch?, summary?}
  created_by TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), terminal_at TIMESTAMPTZ
);
CREATE UNIQUE INDEX IF NOT EXISTS work_items_idem_uq ON work_items (factory_id, idempotency_key) WHERE idempotency_key IS NOT NULL;
CREATE INDEX IF NOT EXISTS work_items_factory_state_idx ON work_items (factory_id, state, created_at DESC);
CREATE INDEX IF NOT EXISTS work_items_active_idx ON work_items (state, updated_at) WHERE state IN ('queued','running','awaiting_gate','blocked');
CREATE INDEX IF NOT EXISTS work_items_pr_idx ON work_items ((result->>'pr_url')) WHERE result ? 'pr_url';

CREATE TABLE IF NOT EXISTS stage_runs (
  id TEXT PRIMARY KEY, work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
  stage TEXT NOT NULL,                                    -- stage name (leaf; group cho entry turn)
  kind TEXT NOT NULL CHECK (kind IN ('stage','foreman_turn')), purpose TEXT,  -- entry|gate_when|transition
  worker TEXT NOT NULL, attempt INT NOT NULL DEFAULT 1,
  run_id TEXT NOT NULL UNIQUE,                            -- run_<ulid> hệ run hiện có
  task_id TEXT NOT NULL, lane TEXT NOT NULL DEFAULT 'slow', session_key TEXT,  -- task_id = budget_task_id
  state TEXT NOT NULL CHECK (state IN ('queued','running','completed','failed','cancelled')),
  prompt_sha256 TEXT, started_at TIMESTAMPTZ, ended_at TIMESTAMPTZ,
  output_json JSONB, output_text TEXT, error_code TEXT, error_message TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS stage_runs_wi_idx ON stage_runs (work_item_id, created_at DESC);
CREATE UNIQUE INDEX IF NOT EXISTS stage_runs_one_live_uq ON stage_runs (work_item_id) WHERE state IN ('queued','running');

CREATE TABLE IF NOT EXISTS work_item_events (
  id BIGSERIAL PRIMARY KEY, work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
  seq BIGINT NOT NULL, type TEXT NOT NULL,
  actor_type TEXT NOT NULL CHECK (actor_type IN ('human','agent','foreman','system','source')), actor_id TEXT NOT NULL,
  stage_run_id TEXT, gate_id TEXT, decision_id TEXT, payload JSONB NOT NULL DEFAULT '{}',
  occurred_at TIMESTAMPTZ NOT NULL DEFAULT NOW(), UNIQUE (work_item_id, seq)
);
CREATE INDEX IF NOT EXISTS work_item_events_wi_idx ON work_item_events (work_item_id, seq);

CREATE TABLE IF NOT EXISTS work_item_messages (              -- conversation của foreman
  id BIGSERIAL PRIMARY KEY, work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
  role TEXT NOT NULL CHECK (role IN ('user','foreman','stage','system')),
  actor_type TEXT NOT NULL CHECK (actor_type IN ('human','agent','foreman','system','source')), actor_id TEXT NOT NULL,
  message_kind TEXT NOT NULL DEFAULT 'chat' CHECK (message_kind IN ('chat','question','answer','gate','handoff','stage_report','notice')),
  body TEXT NOT NULL, ref_kind TEXT, ref_id TEXT, run_id TEXT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS work_item_messages_wi_idx ON work_item_messages (work_item_id, id);

CREATE TABLE IF NOT EXISTS gate_decisions (
  id TEXT PRIMARY KEY,                                    -- gate_<ulid>
  work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
  stage_run_id TEXT NOT NULL REFERENCES stage_runs(id) ON DELETE RESTRICT,
  stage TEXT NOT NULL, gate TEXT NOT NULL, attempt INT NOT NULL DEFAULT 1,
  approval_id TEXT UNIQUE,                                -- apr_...; NULL khi not_opened
  decision TEXT NOT NULL DEFAULT 'pending' CHECK (decision IN ('pending','approved','changes_requested','expired','cancelled','not_opened')),
  prompt TEXT NOT NULL, outputs TEXT NOT NULL, when_text TEXT, evidence_id TEXT,
  opened_by TEXT NOT NULL, opened_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  decided_by TEXT, decided_at TIMESTAMPTZ, reason TEXT,
  UNIQUE (stage_run_id, gate, attempt)
);
CREATE UNIQUE INDEX IF NOT EXISTS gate_decisions_active_uq ON gate_decisions (stage_run_id, gate) WHERE decision IN ('pending','approved','changes_requested');
CREATE INDEX IF NOT EXISTS gate_decisions_pending_idx ON gate_decisions (decision, opened_at) WHERE decision = 'pending';

CREATE TABLE IF NOT EXISTS decision_evidence (               -- bổ sung F16; dev_<ulid>
  id TEXT PRIMARY KEY, work_item_id TEXT NOT NULL REFERENCES work_items(id) ON DELETE RESTRICT,
  event_id BIGINT, kind TEXT NOT NULL CHECK (kind IN ('entry','gate_when','transition')),
  method TEXT NOT NULL CHECK (method IN ('deterministic','foreman')), stage TEXT,
  candidates JSONB NOT NULL DEFAULT '[]', chosen JSONB NOT NULL DEFAULT '{}',
  rationale TEXT NOT NULL DEFAULT '', confidence NUMERIC(4,3), inputs_sha256 TEXT NOT NULL,
  judge_run_id TEXT, worker TEXT, model TEXT, created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS decision_evidence_wi_idx ON decision_evidence (work_item_id, created_at);
~~~

`work_item_events.seq = COALESCE(MAX(seq),0)+1` trong transaction đã khoá row `work_items` (UNIQUE là chốt cuối). `gate_decisions.decision` cũng ghi `not_opened` (khi `when=false`, có `dev_` evidence) và `expired` (reissue); `UNIQUE active` chỉ áp cho pending/approved/changes_requested.

## 5. Blueprint runtime

**5.1 Compile.** `DefinitionReader` (narrow, phía F16): `Snapshot(ctx, fdefID)`, `ActiveDefinition(ctx, factoryID)` — F15 `internal/factory/definition.Store` cung cấp. Xác minh `factory_id` + workspace. Compile từ `snapshot.files` bằng `definition.Parse(files)` (giữ **thứ tự gates** theo YAML, không dựa map-order JSONB) → `Compiled{Worker, Start []Edge, Stages map[string]StageSpec, GateOrder map[string][]string}`; `StageSpec{Worker, Prompt, Inputs, Outputs, Gates []GateSpec, To []Edge, Scope *Compiled}`; Edge `{Target, When string; Index int}`. `{file: ...}` resolve từ snapshot; thiếu → 422. Validate `x-aegis` targets. `blueprint` vắng → synthesize 1 leaf `respond` (worker foreman, `start.to=respond`, `to=end`, prompt "respond to the request using foreman instructions"). Cache compiled theo `(fdef_id, sha256)` optional.

**5.2 Entry.** `start_stage` (optional, bổ sung; F19 stage-targeted automation/benchmark) → vào thẳng stage đó; leaf trong nested scope thì `current_scope` set theo path của leaf. F18 worker-target: chọn stage đầu tiên theo document order có `worker=<worker>` rồi dùng `start_stage` (F16 không thêm `start_worker`). Ngược lại `start.to`: string → deterministic; array → foreman turn `purpose=entry`, evidence `kind=entry` (không được trỏ `end`). Không match → `awaiting_human`. Target là group → §5.6; leaf → §5.3.

**5.3 Stage execution / dispatch.**

- (a) **Budget guard**: nếu `budget_limit_tenths>0 && TaskBudget.Spent(budget_task_id) >= limit` → `work_item.transition` → `blocked budget_exhausted`, không enqueue. Limit `TaskBudget.SetLimit(budget_task_id, limit)` **một lần** lúc tạo; mọi run charge vào cùng task qua `RunObserver` hiện có.
- **(b)** Tạo `stage_runs`: `kind=stage, attempt=prev+1 (lần đầu 1; F16 không auto-retry — retry qua followup), run_id=run_<ulid>, task_id=budget_task_id, lane=slow, session_key="<wi>|<scope>|<worker>", state=queued`.
- **(c)** Gọi seam F17 `worker.Resolver.Prepare(ctx, StageRequest{WorkItem, Snapshot, StageName, StageSpec, Attempt, TaskClass, Context}) → PreparedInvocation{Prompt, PromptSHA256, Engine, Model, Profile, RunnerLabels, ...}`; F16 đưa `StageSpec.Prompt` = prompt (resolve file) + inputs/outputs + envelope template; `TaskClass` = stage `x-aegis.taskClass` (nếu có; F17 dùng routing); F17 ghép worker instructions/skills/grounding. Chưa có F17: fallback đọc body `workers/<name>/worker.md` + `x-aegis.engine/model` nếu có (engine rỗng → daemon default).
- **(d)** `queue.Enqueue(DispatchTask{WorkspaceID, PrincipalID: work_item.created_by, TaskID: budget_task_id, TenantID:"tnt_default", RunID, Lane:"slow", Prompt: prepared.Prompt, Engine: prepared.Engine, SessionID: prepared.SessionID, Context:{work_item_id, stage_run_id, stage, kind:"stage"}})`.
- **(e)** OK → `stage_run.state=running`, `active_stage_run_id`, `state=running`, `stage.started`. Enqueue lỗi → stage_run failed `enqueue_failed`, work item `blocked dispatch_failed`.
- **(f)** Terminal: NATS consumer tap + reconcile tick; **claim atomic** bằng `UPDATE stage_runs SET state=..., ended_at=NOW(), output_json=..., output_text=..., error_code=... WHERE id=$1 AND state IN ('queued','running') RETURNING`; 0 row → ignore. `completed` → `stage.completed` rồi §5.4; `failed` → `stage.failed`, `blocked stage_failed`; `active_stage_run_id=NULL`.
- **(g)** **Output capture**: tap buffer `stdout` của stage_run (bounded 256 KiB, tail) → terminal parse block `aegis-output` hợp lệ cuối; `output_text` = 64 KiB cuối; `output_json` = `{summary, outputs, pr_url?, branch?}`; thiếu/lỗi JSON → `{summary: text≤2KiB, outputs:{}, unstructured:true}` (ghi `output_parse_error`, vẫn tiếp tục); `pr_url`/`branch` merge `work_items.result`.

**Envelope stage (cuối prompt, F17 giữ nguyên):** fenced block `aegis-output` chứa JSON `{"summary":"<≤500>","outputs":{...},"pr_url":"?","branch":"?"}`.

**Hai trường tùy chọn (AG-04):** `ignored_instructions: [{where, what}]` (giữ tối đa 10 mục; foreman cũng báo được trong `aegis-decision`) → event và audit `stage.ignored_instructions`, bị bỏ khỏi `output_json`, không bao giờ làm bước lỗi. `needs_input: {question, done_so_far}` thay cho kết quả → stage_run `cancelled` với `error_code=needs_input` (bỏ `_verify`), event `stage.needs_input`, work item `awaiting_human`; câu trả lời chạy lại chính bước đó. Quá 2 câu hỏi mỗi bước → `ask_human` như foreman.

**5.4 Gates (sau stage completed).** Duyệt `GateOrder[stage]`; tra `gate_decisions` mới nhất của `(stage_run_id, gate)`: `approved`/`changes_requested`/`not_opened` → gate kế; `pending` → chờ; `expired` → reissue; chưa có row: `when` vắng → mở (deterministic, `dev_`); `when` có → foreman turn `purpose=gate_when` (`gate_open`/`gate_skip` + `dev_` kind=`gate_when`); skip → `gate_decisions{decision:not_opened, evidence_id}`, gate kế. Mở gate: insert `gate_<ulid>` `attempt=1 decision=pending` + approval (§6) + `gate.opened`; work item `awaiting_gate`; **chỉ một gate mở tại một thời điểm** (ordered pause points). Sau khi người quyết định (`approved`/`changes_requested`): state `running`, `gate.decided` + `work_item.transition`; quay lại duyệt gate kế; hết gates → §5.5. Gate đã quyết không mở lại cùng stage_run (loop = stage_run mới → gate mới).

**5.5 Transition evaluator (ordered, first match) + evidence.**

- Candidates = `stage.to`: string ⇒ 1 edge vô điều kiện; array ⇒ giữ thứ tự (index 0..n-1); `end` = kết thúc scope.
- **Deterministic fast-path** (`method=deterministic`): `to` string → chọn ngay; gate vừa quyết có `x-aegis.onApprove|onChangesRequested` → target đó; entry string → stage đó.
- **Ngoài fast-path** → `stage_runs.kind=foreman_turn, purpose=transition, worker=foreman, stage=current_stage` (run_id mới, cùng budget_task_id), prompt §5.7 kèm candidates đánh số `index, stage, when`; bắt buộc envelope fenced `aegis-decision` → `{"action":"advance","to":"spec","rule_index":0,"why":"...","confidence":0.86}` hoặc `{"action":"ask_human","question":"..."}`. Validate `rule_index` hợp lệ + `to` == candidate[index].target; invalid → retry 1 lần (attempt+1), vẫn sai → `failed` (`foreman_decision_invalid`) + `work_item.failed`; không đoán bừa. `ask_human` → `awaiting_human` + message foreman (question) + transition.
- Chọn target: ghi `decision_evidence` (`dev_<ulid>`, `kind=transition|entry|gate_when`, `method=foreman|deterministic`, `candidates=[{index,to,when,verdict}]`, `chosen={to}`, `rationale`, `confidence`, `inputs_sha256`, `judge_run_id`, `worker`, `model`, `event_id`) + `work_item.transition{..., decision_id}`.
- Target `end`: root → `done` (`work_item.completed` reason `blueprint_end`; nếu `result.pr_url` → `work_item.handoff` direction `to_human`); nested → §5.6.
- Không edge khớp → foreman phải `ask_human` (không tự chọn edge đầu).

**Evidence format (lưu `decision_evidence`, embed trong response events):**
~~~json
{"id":"dev_01J...","kind":"transition","method":"foreman","stage":"spec",
 "candidates":[{"index":0,"to":"spec","when":"...revise...","verdict":"not_selected"},
               {"index":1,"to":"implement","when":"...approved...","verdict":"selected"}],
 "chosen":{"to":"implement"},"rationale":"gate approved; spec ready","confidence":0.86,
 "inputs_sha256":"<sha256 inputs chuẩn hoá>","judge_run_id":"run_...","worker":"foreman","model":"claude:..."}
~~~

**5.6 Inline nested scope.** Group = stage có `worker` + `start` + `stages` (không `prompt`); F15 đã validate (tên global-unique, edge cùng scope, `end` reachable, containment acyclic, root=foreman, foreman không staffed trong nested). Enter group: push `{group, worker}` vào `work_items.current_scope`; `current_stage=group`; đánh giá `start.to` của scope (entry, stage=group); leaf trong scope chạy §5.3. Không tạo stage_run cho group. `to: end` trong nested → pop frame; coi group vừa completed (output = summary leaf hoàn tất gần nhất trong scope; kèm outputs các leaf trong context) → gates của group (nếu có) rồi `to` của group ở scope cha. "Cùng worker inline / khác worker child run" của OFS: F16 vẫn dispatch mọi leaf qua `DispatchTask`; `stage_runs.session_key = <wi>|<scope_path>|<worker>` là hint để F17 resume session; F16 không bảo đảm conversation continuity xuyên stage (F17 sở hữu).

**5.7 Foreman conversation (D2).** `workerRole: foreman` là worker điều phối root; identity từ snapshot (fallback tên `foreman`). Foreman turn prompt = worker instructions (F17) + protocol F16 (decision grammar, cấm tự thực thi stage) + title/body + conversation cuối (≤20 message / 16 KiB) + stage outputs/gate outcomes + candidates/gate `when` + evidence constraints. Foreman không approve gate, không dispatch trực tiếp — chỉ trả JSON decision.
- **Conversation** = `work_item_messages` (role `user|foreman|stage|system`; kind `chat|question|answer|gate|handoff|stage_report|notice`; body ≤32 KiB; `run_id` cho output foreman turn; `ref_kind/ref_id` cho gate/stage_run). `GET .../messages` đọc; source thread (F19) nhận bản sao qua `ReplySink.Send(ctx, Reply{WorkItem, SourceRef, Kind, Body, Refs})` best-effort (lỗi chỉ log).
- **Vòng lặp** driver durable (không giữ goroutine state): `trigger (create | run terminal | gate decision | followup | hand-back | merge | tick)` → khoá work item → nạp context → dispatch stage/foreman turn → chờ hook/tick → thu output → gates → transitions → hỏi người / hoàn tất; crash-safe vì tái nhập từ DB.
- Message cho người: `question`, `notice` (gate opened/expired, stage failed), câu trả lời cuối (done). `awaiting_human` = câu hỏi tự do; `awaiting_gate` = câu hỏi gate có approval record — **không trộn**; gate chỉ quyết qua approval endpoint.

## 6. Gates ↔ approval broker (anchor §3.9)

| Trường approval | Giá trị |
|---|---|
| `Action` | `"factory.gate"` |
| `TaskID` | `"wi:" + work_item_id` (đúng anchor; không phải TaskBudget key) |
| `RunID` | rỗng — tránh F5 escalation auto-deny gửi `run.cancel` vào run đã kết thúc |
| `RiskClass` / `PrincipalID` | `write.shared` / `"system:foreman"` (gate là yêu cầu của foreman; human requester vẫn quyết được) |
| `WorkspaceID` | workspace của work item |
| `Payload` | `{"work_item_id","stage","gate_id","gate","stage_run_id","attempt","prompt","outputs","approver"?}` — 3 key đầu bắt buộc |
| `TTLSeconds` | 86400 (để F5 escalation 1h→4h→24h chạy trọn; `AEGIS_GATE_TTL_SECONDS`) |

**Tạo approval** qua helper dùng chung với `POST /api/v1/approvals` (F5: `approval.Routing.Lookup` → `payload.approver`; `Notifier.Send("approval.pending")`; audit `approval.create`) — không HTTP nội bộ, không bản ghi approval thứ hai. **Quyết định** chỉ qua `POST /api/v1/approvals/{id}/decision`; F16 thêm `ApprovalDeps.GateHook func(ctx, capability.Approval)` gọi **sau khi** approval state + audit persist, plus reconcile tick poll pending gate_decisions (safety net cho webhook receiver/CLI/auto-deny). Không có route gate-decision riêng (cố ý: không bypass decision-auth).

| Approval state / người quyết | `gate_decisions.decision` | Work item |
|---|---|---|
| `approved` | `approved` | → `running`; `gate.decided`; gates/transitions tiếp |
| `denied` bởi human (không phải `system:escalation`) | `changes_requested` | → `running`; `reason` = DecisionReason; context transition gồm outcome + giải thích |
| `denied` bởi `system:escalation` (auto-deny 24h) hoặc `expired` | `expired` | **reissue**: gate_decisions attempt+1 + approval mới; state giữ `awaiting_gate`; `gate.decided` (expired, actor=system) + `gate.opened` (gate_id mới) |
| work item cancel | `cancelled` | approval pending hết hiệu lực; quyết định muộn broker vẫn ghi nhưng gate hook bỏ qua |
| gate `when=false` | `not_opened` (không approval) | gate kế |

**Decision auth** kế thừa `router.AuthorizeDecision`: agent luôn 403 `decision.kind_agent`; workspace access; self-approval (ID == approval.PrincipalID) — PrincipalID=`system:foreman` nên không trùng principal người ⇒ người tạo work item vẫn trả lời gate được (đúng hội thoại foreman); routing approver advisory như F5. TTL/escalation/routing/notifier giữ nguyên. Gate **không** cấp quyền merge (D7). **Gate chờ mãi**: không timeout auto-advance/auto-approve; không ai trả lời → F5 escalation 1h nhắc → 4h on-call → 24h auto-deny ⇒ `expired` → reissue approval mới, vẫn `awaiting_gate`; chỉ quyết định người (approve/deny) hoặc cancel mới rời gate. **Follow-up sau gate**: `reason` người được đưa vào context transition evaluation kế; follow-up thêm lúc `awaiting_gate` chỉ lưu message.

## 7. API — `/api/v1` (sau auth group) và wiring

Routes trong `internal/router/work_item_routes.go` (pattern `internal/router/automation_routes.go`: `app.Group("/api/v1", auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger))`). Kiểm tra workspace access từ principal; sai workspace → **404** (không lộ tồn tại). Lỗi: `{"error":"<message>","code":"<machine_code>"}`.

| # | Route | Mục đích |
|---|---|---|
| 1 | `POST /api/v1/factories/{id}/work-items` | tạo (201; idempotent replay 200) |
| 2 | `GET /api/v1/factories/{id}/work-items` | list (`state`, `source`, cursor) |
| 3 | `GET /api/v1/work-items/{id}` | trạng thái + `open_gates` + `active_stage_run` |
| 4 | `GET /api/v1/work-items/{id}/events` | timeline (`after_seq`, `limit`) |
| 5 | `POST /api/v1/work-items/{id}/followups` | follow-up / trả lời câu hỏi |
| 6 | `POST /api/v1/work-items/{id}/cancel` | cancel |
| B1 | `GET /api/v1/work-items/{id}/messages` | **bổ sung**: conversation foreman (`after_id`, `limit`) |

**7.1 Create.** Header `Idempotency-Key` và/hoặc body `idempotency_key` (nếu cả hai phải khớp; F19 truyền key ổn định từ source event). Body: `{title, body, source?, source_ref?, definition_snapshot_id?, start_stage?, budget_usd?, idempotency_key?}` (`title` ≤200 ký tự, `body` ≤64 KiB, `source_ref` JSON object ≤8 KiB). `source` mặc định `api`, allowlist `api|mcp|github|linear|slack|webhook|automation|cron|self_improvement|benchmark`. `budget_usd` > 0 hoặc default `x-aegis.budget.maxUsdPerTask` (shape F15 `{maxUsdPerTask?, maxRunsPerTask?, maxDepth?}`; USD ×1000 → tenths); thiếu → 400 `budget_required`. Nếu có `maxRunsPerTask`: vượt số stage_run của work item → `blocked runs_cap_exhausted`. `definition_snapshot_id` vắng → active `factories.definition_id`; phải thuộc factory (→ 422 `definition_snapshot_mismatch`). `start_stage` phải tồn tại (→ 422 `unknown_stage`). Response `201`: `{"id":"wi_...","factory_id":"fac_...","workspace_id":"ws_...","definition_snapshot_id":"fdef_...","state":"queued","current_stage":null,"source":"github","budget_task_id":"tsk_...","budget_limit_tenths":2500,"created_at":"..."}`. Replay: `200` + `"idempotent_replay":true` (không thêm event/audit).

**7.2 Đọc.** `GET /factories/{id}/work-items?state=&source=&limit=50&cursor=<created_at>,<id>` → `{items:[{id,title,state,current_stage,source,definition_snapshot_id,created_at,updated_at}], next_cursor}` (`limit` 1..200). `GET /work-items/{id}` → `{id,factory_id,workspace_id,definition_snapshot_id,source,source_ref,title,body,state,current_stage,current_scope,state_version,budget_task_id,budget_limit_tenths,result,created_by,created_at,updated_at,terminal_at,active_stage_run:{id,stage,worker,run_id,state,attempt}|null,open_gates:[{gate_id,gate,stage,approval_id,approval_state,prompt,outputs,when,attempt}],last_event_seq}`. `GET /work-items/{id}/events?after_seq=0&limit=200&type=` → `{items:[{seq,type,actor_type,actor_id,stage_run_id,gate_id,decision_id,occurred_at,payload, decision?:{...}}], last_seq}` (`limit` ≤500; `decision` = full evidence row khi có `decision_id`). `GET /work-items/{id}/messages?after_id=0&limit=100` → `{items:[{id,role,actor_type,actor_id,message_kind,body,ref_kind,ref_id,run_id,created_at}], next_cursor}`. 404 `work_item_not_found`; 404 factory không thuộc workspace.

**7.3 Follow-up.** `POST /work-items/{id}/followups` body `{body, reply_to_message_id?, budget_usd?}` (body bắt buộc ≤32 KiB; `budget_usd` chỉ nâng trần > spent → `TaskBudget.SetLimit`). Actor = principal người/agent. Ghi `work_item_messages` role=`user` (`message_kind=answer` nếu `awaiting_human` và reply tới câu hỏi, ngược lại `chat`), phát `work_item.message`. Hiệu ứng theo state: `awaiting_human` → `running` + transition + foreman turn (câu trả lời trong context); `blocked` → `running` + foreman turn (retry/redirect; `budget_usd` nếu có); `done` → `running` (reopen) + foreman turn với `current_stage` cuối; `queued`/`running` → chỉ append message (context turn kế); `awaiting_gate` → **chỉ append message**, state giữ nguyên (không phải quyết định gate); `cancelled`/`failed` → **409 `work_item_closed`**. Response `202 {accepted:true, work_item_id, state, message_id, event_seq}`. Lỗi 400 `body_required`, 404, 409 `work_item_closed`, 422 `budget_not_increase`.

**7.4 Cancel.** `POST /work-items/{id}/cancel` body `{reason?}`. Trong 1 tx: khoá item; `cancelled` → 200 idempotent; `done`/`failed` → 409 `work_item_terminal`; ngược lại `state=cancelled, terminal_at=NOW()`, active stage_run → `cancelled` + phát cancel cho run đang chạy bằng cùng đường `EmitRunCancel` (`internal/router/approve.go`), pending gate_decisions → `cancelled` (approval để broker hết hạn; quyết định muộn bị gate hook bỏ qua), `work_item.cancelled` + audit. Response `200 {id,state:"cancelled",cancelled_at,runs_cancelled:[run_...],gates_cancelled:[gate_...]}`. Không enqueue mới sau cancel.

**7.5 Merge notification seam (F19 gọi, không phải route công khai).** `internal/factory/workitem.Service.OnMergeNotification(ctx, MergeNotification{WorkItemID, Repo, PRURL, PRNumber, MergeCommitSHA}) error`: resolve theo `WorkItemID` hoặc `result->>'pr_url'` (→ `ErrNotFound`); `done` → no-op idempotent; `cancelled`/`failed` → chỉ audit, không đổi state; còn lại → `done` (`work_item.completed{reason:"merge_notified",...}`), cancel active run/gates best-effort, audit. F19 nối webhook HMAC → seam. Merge authority vẫn thuộc repo/branch protection (D7).

**7.6 Wiring.** `cmd/gateway/main.go` `Config`: thêm `WorkItemService` (nil = không mount); `NewApp` gọi `router.RegisterWorkItemRoutes(app, idp, ledger, svc)` + đăng ký 4 MCP tool. `cmd/gatewayd/main.go`: store Postgres khi `AEGIS_PG_DSN` (như automation), ticker `workitem.Tick` mỗi 10s, `ApprovalDeps.GateHook`, `NatsConsumer.RunEventListener`. `cmd/gateway/nats_consumer.go`: tap optional gọi mọi run event (cạnh `RunObserver`). Module: `internal/factory/{workitem,blueprint,foreman}/`, `internal/router/{work_item_routes,mcp_factory_tools}.go`. **StageTerminalHook** (F18): gọi sau claim terminal commit + `stage.completed` + `Advance` (F18 `eval.OnRunTerminal`; F18 tick là backstop).

## 8. MCP tools (anchor §3.8)

Visible trong `MCPRegistry` (`internal/router/mcp_tools.go`); handler nhận principal qua context: bổ sung additive `auth.WithPrincipal` / `auth.PrincipalFromContext` và set trong `RegisterMCPToolRoutesWithPolicy` (hiện `MCPHandler` chỉ nhận ctx). Tool vẫn qua `PolicyGate.Wrap` (R13); chưa có rule → `ask` (fail-closed). Workspace lấy từ principal, không từ args.

| Tool | Args required / optional | Kết quả | Lỗi chính |
|---|---|---|---|
| `aegis_work_item_create` | `factory_id,title,body`; opt `source,source_ref,definition_snapshot_id,budget_usd,start_stage,idempotency_key` | như `201` §7.1 | 400/404/422/403 policy |
| `aegis_work_item_get` | `work_item_id`; opt `after_seq` | `{work_item, events, open_gates}` | 404, 403 |
| `aegis_work_item_followup` | `work_item_id,body`; opt `budget_usd` | như §7.3 | 400, 404, 409 closed, 403 |
| `aegis_work_item_hand_back` | `work_item_id,note`; opt `branch,pr_url,head_sha` | `{work_item_id,state:"running",event_seq,message_id}` | 400 `note_required`; 404; 409 `work_item_busy`/`gate_pending`/`work_item_closed`; 403 |

**Hand-back** (Factory MCP): agent local đã đọc `aegis_work_item_get` + messages/events, trả lại bằng `aegis_work_item_hand_back`: append message role `user` `message_kind=handoff` (actor agent), phát `work_item.handoff{direction:"to_factory",note,branch,pr_url,head_sha,from_state}`, `work_item.transition` → `running`, cập nhật `result.pr_url`; driver chạy foreman turn với note. Allowed: `awaiting_human`, `blocked`, `done` (reopen); `queued`/`running` → 409 busy; `awaiting_gate` → 409 gate_pending (phải quyết gate). Hand-back không tự chọn stage / không quyết gate. Thêm rule allow cho 4 tool vào policy mẫu; test R13 chứng minh tool mới bị gate.

## 9. Idempotency & concurrency

| Chỗ | Cơ chế |
|---|---|
| Tạo trùng (webhook retry, double click) | `INSERT ... ON CONFLICT (factory_id, idempotency_key) DO NOTHING RETURNING *`; miss → `SELECT` existing → 200 replay, không event/audit. UNIQUE DB race-safe, scoped factory |
| Stage terminal trùng (NATS dup / hook+tick) | `UPDATE stage_runs SET ... WHERE id=$1 AND state IN ('queued','running') RETURNING` — 1 caller thắng, còn lại no-op |
| Tick đồng thời / hook + tick | mọi bước trong `SELECT ... FROM work_items WHERE ... FOR UPDATE SKIP LOCKED`; `Tick` batch 50/10s; 1 live run/item (`stage_runs_one_live_uq`) |
| Gate mở / quyết định trùng | UNIQUE active `(stage_run_id, gate)` + `attempt`; `UPDATE gate_decisions SET decision=... WHERE id=$1 AND decision='pending'` chỉ 1 lần; gate hook idempotent |
| Approval decision trùng | broker trả 409 nếu terminal; hook chỉ chạy khi gate row còn `pending` |
| Follow-up retry | message append (không dedupe bắt buộc); caller dùng `reply_to_message_id`; tương lai `Idempotency-Key` cho followup |
| Stage retry | mỗi retry = stage_run mới, run_id mới, attempt tăng; Asynq TaskID (`run_id`) unique |
| Cancel trùng | `cancelled` → 200 idempotent; terminal khác → 409 |

`Tick` (reconcile): quét work item `state IN (queued,running,awaiting_gate,blocked)` không có live stage_run: (a) `queued` → start; (b) `running` không live run → drive tiếp; (c) `awaiting_gate` → poll gate_decisions pending → `ApprovalStore.Get` → terminal thì gọi cùng handler; (d) live stage_run quá `AEGIS_STAGE_TIMEOUT` (2h) → claim failed `stage_timeout` → blocked; (e) run đã terminal trong RunStore → OnRunTerminal. Tick và hook dùng chung `Service.Advance(ctx, wiID)` (khoá row).

## 10. Budget, capability, audit — tích hợp code hiện có

- **Dispatch:** `queue.DispatchTask` (`internal/queue/scheduler.go:33-48`), `queue.Enqueue` (`scheduler.go:116`) là điểm tắc duy nhất. `TaskID=budget_task_id`, `RunID` mới, `Lane="slow"`, `Context` mang `work_item_id/stage_run_id/stage/kind`; F17 có thể thêm field `Model/Profile/ReasoningLevel/RunnerLabels/WorkerInvocationID` (optional).
- **Budget:** `internal/budget/task_budget.go` (`SetLimit/Spent`), `internal/budget/run_accounting.go` (RunObserver). SetLimit 1 lần lúc tạo; mọi run (stage + foreman_turn) dùng chung task; guard trước dispatch; vượt → `blocked budget_exhausted` (không silent); followup chỉ nâng trần.
- **Capability/policy:** HTTP sau `auth.RequireBearerHandler` + `audit.RecordMiddlewareFor` (R1); MCP qua `PolicyGate` (R13); `AuthorizeDecision` cho gate; `DispatchTask.PrincipalID` giữ principal gốc; F16 không mint capability mới (F17 lo worker token).
- **Audit** (`internal/audit/ledger.go:16-43`): append `work_item.created`, mỗi `work_item.transition` (kèm evidence ref), `gate.decided`, `work_item.completed`, `work_item.cancelled`, `work_item.failed`, `work_item.handoff`. `audit.Event{TaskID:"wi:"+id, RunID, PrincipalID, Action, Outcome:"ok|failed", Command:"evidence=dev_<ulid>; chosen=<target>"}` (audit ledger không có cột payload; `dev_*` là bản ghi đầy đủ). Gate approval đã có audit `approval.*` từ broker (kèm ApprovalID) — không nhân đôi.
- **Gate code:** `internal/capability/state.go:26-78`; `internal/approval/{postgres_store,escalation,escalation_integration,worker,notifier,idempotency,policy}.go`; `internal/router/approval.go` (create/decision), `internal/router/decision_auth.go:83-97`, `internal/router/approve.go` (EmitRunCancel).
- **Legacy Profile B:** `node-daemon/executors/sdlc.mjs` (6 chặng hardcoded) và `engine_matrix.mjs`/`daemon.mjs` vẫn là executor hiện có; F16 không sửa `sdlc.mjs`; blueprint stage dùng cùng dispatch/engine matrix. `x-aegis.engine/profile/model` (F17) vào `DispatchTask.Engine`/prepared.
- **Migrations/wiring:** `db/migrations/0017_work_items.sql` (mới, up-only, sha256 identity — R7); không sửa `0007_approvals.sql`, `0015_automations.sql` hay file đã ship. `cmd/gateway/main.go:58-117,224-257` (Config + route/MCP wiring), `cmd/gateway/nats_consumer.go:75-137` (tap), `cmd/gatewayd/main.go:392-406` (tick mẫu từ `internal/automation`), `internal/router/mcp_tools.go:15-155` (registry), `internal/router/policy_gate.go:49` (Wrap).

## 11. Ma trận lỗi

| Tình huống | Code / HTTP | State | Ứng xử |
|---|---|---|---|
| thiếu title/body | `400 invalid_request` | — | không tạo |
| budget thiếu/<=0 | `400 budget_required` | — | không tạo (D4) |
| factory không tồn tại / khác workspace | `404 factory_not_found` | — | không lộ tồn tại |
| snapshot khác factory / unknown stage | `422 definition_snapshot_mismatch` / `unknown_stage` | — | không tạo |
| compile lỗi (x-aegis target, prompt file) | `422 blueprint_invalid` | — | không tạo |
| idempotency key trùng | `200 idempotent_replay` | giữ nguyên | trả item cũ, không event |
| followup khi cancelled/failed | `409 work_item_closed` | không đổi | — |
| followup khi awaiting_gate | `202 accepted` | `awaiting_gate` | lưu message, không phải gate decision |
| followup khi done | `202 accepted` | `running` (reopen) | foreman turn |
| enqueue lỗi | — | `blocked dispatch_failed` | stage_run failed; retry qua followup |
| stage run failed | — | `blocked stage_failed` | `stage.failed`; followup retry/redirect |
| stage timeout (reconcile) | — | `blocked stage_timeout` | stage_run failed; `EmitRunCancel` best-effort |
| output block thiếu/JSON lỗi | — | tiếp tục | `unstructured` + `output_parse_error`; evaluator dùng text |
| foreman envelope invalid lần 1 | — | `running` | retry foreman turn |
| foreman envelope invalid lần 2 | — | `failed foreman_decision_invalid` | `work_item.failed` + audit |
| không condition nào khớp | — | `awaiting_human` | foreman hỏi; không tự chọn |
| budget chạm trần trước dispatch | — | `blocked budget_exhausted` | transition; không enqueue |
| approval create fail | — | `blocked gate_open_failed` sau rollback | tick retry; lỗi kéo dài → 503 |
| người quyết approve/deny | — | `running` | mapping §6 |
| approval expired / auto-deny | — | `awaiting_gate` | reissue approval mới + gate.decided(expired) |
| agent quyết gate | `403 decision.kind_agent` | không đổi | decision-auth |
| cancel done/failed | `409 work_item_terminal` | không đổi | — |
| cancel cancelled | `200 idempotent` | `cancelled` | — |
| hand-back queued/running; awaiting_gate; closed | `409 work_item_busy`; `gate_pending`; `work_item_closed` | không đổi | — |
| merge notification done / cancelled / không thấy PR | no-op / audit only / `ErrNotFound` | done / không đổi | idempotent; F19 trả 404 |
| MCP policy ask/deny | `202`/`403` (PolicyGate) | không đổi | R13 |
| concurrent tick/hook | — | — | row lock + claim; 0 side effect trùng |

## 12. Test plan

| Tầng | File (dự kiến) | Cases |
|---|---|---|
| Unit | `internal/factory/blueprint/{compile,evaluator,envelope}_test.go` | OFS examples; gate order; x-aegis validate; first-match; string fast-path; `when`/onApprove; no-match→ask; envelope parse/retry; blueprint-less; nested scope |
| Unit | `internal/factory/workitem/{state,evidence}_test.go` | transition table §3; illegal transitions; seq monotonic; `dev_` format; inputs_sha256 |
| Store PG | `internal/factory/workitem/store_pg_test.go` | 0017 lên DB trống; CHECK state; unique idem/live run/active gate; restrict |
| Service (fake Enqueuer/Resolver/ApprovalStore) | `internal/factory/workitem/service_test.go` | happy 2-stage; gate approve/deny/expired→reissue; awaiting_human→followup; blocked→followup; done reopen; cancel; merge; budget guard; invalid foreman; nested scope |
| Router | `internal/router/{work_item_routes,mcp_factory_tools}_test.go` | 201/200 replay/400/404/409; workspace scope; after_seq; followup mapping; messages; 401 no auth; 4 tool schema/principal; PolicyGate ask/deny; hand-back errors |
| Integration (Go) | `tests/integration/work_item_{flow,gate,concurrency}_test.go` | NATS tap giả + fake queue + real PG: stage→completed→transition; approval payload `factory.gate`/`wi:`; approve/deny; expired→reissue; 2 create cùng key → 1 wi; 2 terminal event → 1 advance; 2 tick song song |
| Integration (mjs) | `tests/integration/work_item_blueprint_e2e_test.mjs` | OFS example blueprint (3 stage + gate) chạy hết; `stage_runs.run_id`; audit + evidence + message |
| Migration/Rules | `tests/integration/migration_test.go`, `tests/integration/load_bearing_rules_test.mjs` | 0017 apply + idempotent; F16-L1–L3 |

**Load-bearing (đề xuất F16 — lead đánh số lại khi merge; F15/F18/F19/F20 cũng đang đề xuất R16+):** **F16-L1** mọi stage_run có `run_id`, mọi dispatch qua `queue.Enqueue` (Enforced by `tests/integration/work_item_dispatch_single_path_test.go`); **F16-L2** mọi transition/gate decision có `decision_evidence` + audit, gate decision chỉ qua approval broker + human decision-auth (`tests/integration/work_item_gate_test.go`); **F16-L3** gate không cấp quyền merge, merge notification chỉ là tín hiệu (`tests/integration/work_item_flow_test.go`).

## 13. Acceptance criteria

- [ ] `0017_work_items.sql` up-only, một transaction, apply sạch DB trống, idempotent; đủ 6 bảng + index/constraint §4.
- [ ] Tạo qua API và MCP → `wi_` `queued`, `work_item.created` + audit; snapshot pin `fdef_`; `budget_task_id=tsk_...`; `SetLimit` gọi 1 lần.
- [ ] Gửi lại cùng `Idempotency-Key` (kể cả đồng thời) → cùng 1 work item, 200 replay, không thêm event.
- [ ] Blueprint mẫu 2–3 stage + 1 gate chạy hết: mỗi stage_run có `run_id`, dispatch qua `queue.Enqueue`, event đủ, state `done`, audit verify OK.
- [ ] Deterministic fast-path không sinh foreman turn (`method=deterministic`); prose transition sinh `dev_*` + `work_item.transition.decision_id` + audit evidence ref.
- [ ] Gate: approval `Action=factory.gate`, `TaskID="wi:"+id`, payload có `work_item_id/stage/gate_id`; approve→approved; deny→changes_requested+reason; agent decide 403; expired→reissue, vẫn `awaiting_gate`, không auto-advance.
- [ ] Follow-up: awaiting_human → running; awaiting_gate chỉ lưu message; done reopen; cancelled/failed 409. Hand-back → `work_item.handoff` + running; merge → done; cancel → cancelled + cancel run + vô hiệu gate pending.
- [ ] Budget vượt trần → blocked budget_exhausted, không enqueue; mọi run charge cùng `budget_task_id`.
- [ ] Mọi route auth + workspace scope; 4 MCP tool qua PolicyGate; F16-L1–L3 xanh; `go test -race ./...`, `make lint`, `gitnexus detect_changes()` sạch; OFS example blueprint chạy không sửa YAML.

## 14. Task breakdown (ước lượng)

| # | Việc | File chính | Est |
|---|---|---|---|
| 1 | Migration 0017 + store Postgres | `db/migrations/0017_work_items.sql`, `internal/factory/workitem/store*.go` | 1.0d |
| 2 | Blueprint compiler + OFS fixtures + x-aegis validate | `internal/factory/blueprint/compile.go` | 1.0d |
| 3 | Envelope parser + decision evidence | `blueprint/envelope.go`, `workitem/evidence.go` | 0.5d |
| 4 | State machine + Service.Advance (gates/transitions/followup/cancel/merge) | `workitem/{service,state}.go` | 1.5d |
| 5 | Dispatcher + foreman turn + worker.Resolver fallback (F17 seam) | `workitem/dispatch.go`, `foreman/turn.go` | 1.5d |
| 6 | Gate ↔ approval broker (create, hook, mapping, expiry reissue, TTL) | `workitem/gate.go`, `router/approval.go` hook | 1.0d |
| 7 | API routes + messages + wiring gatewayd | `router/work_item_routes.go`, `cmd/gateway*` | 0.75d |
| 8 | MCP tools + principal context + policy config/test | `router/mcp_factory_tools.go` | 0.5d |
| 9 | NATS tap + reconcile tick + timeout + run cancel | `cmd/gateway/nats_consumer.go`, `workitem/tick.go` | 1.0d |
| 10 | Unit/PG/router/integration tests + F16-L1–L3 + docs | `internal/**/*_test.go`, `tests/integration/...` | 1.5d |
| **Tổng** | | | **~9.75 ngày (≈ 2 tuần)** |

## 15. Rủi ro & câu hỏi mở

**Rủi ro:** (1) nested scope phức tạp (scope_stack, gate của group, kết thúc scope) → goldens trước, feature flag nếu trượt, ghi giới hạn session (F17). (2) Foreman turn tốn budget/latency → fast-path, retry tối đa 1, cache `inputs_sha256` optional. (3) Output capture phụ thuộc stdout stream + NATS tap; gateway restart giữa run có thể mất buffer → `blocked output_unavailable`; cân nhắc daemon gửi `result_text` (Q7). (4) `PrincipalID=system:foreman` ⇒ người tạo tự approve gate được (đúng hội thoại Warp) — không tách người duyệt. (5) Gate expiry reissue lặp mỗi 24h (escalation/spam) → backoff, max cycles→blocked (Q4). (6) F15/F17 interface drift → interface hẹp + contract test. (7) Auth vào MCP handler: phải bổ sung `auth.WithPrincipal`, nếu không MCP work-item tool phải từ chối (không tin args.workspace_id). (8) `done` reopen khác strict anchor → Q3.

**Câu hỏi mở cần lead chốt:**
1. **Stage groups:** brief ghi "stage groups defer" nhưng F15 nói "F16 nên support inline nested scope" (D1). Spec **support inline nested scope**; chỉ extends/imports defer. Xác nhận?
2. **Gate principal/self-approval:** `PrincipalID=system:foreman` (requester tự quyết được) hay dùng creator làm PrincipalID để self-approval chặn (khi đó cần approver khác)?
3. **Follow-up trên `done`:** cho reopen `done → running` (Warp) hay giữ `done` bất biến (followup 409)?
4. **Gate TTL/expiry:** chọn `expired → reissue → chờ mãi` (như spec) hay `expired → blocked` (cần người resume)? Hằng số TTL 24h?
5. **Gate order:** F15 bảo đảm thứ tự gate (array/summary) hay F16 parse lại `factory.yaml` từ `snapshot.files` mỗi compile?
6. **x-aegis additions:** chấp thuận `gates.<gate>.x-aegis.onApprove|onChangesRequested` (F15 đã đăng ký registry; F16 validate target); stage `x-aegis.taskClass/complexity` là F15/F17, F16 chỉ pass `TaskClass`. Chốt?
7. **Output capture:** gateway tap stdout đủ, hay bổ sung `result_text` trong event `completed` của daemon?
8. **Merge & completion:** blueprint kết thúc bằng handoff PR → `done` ngay (`blueprint_end`) hay chờ merge notification? Spec chọn done khi `end`; merge notification cũng → done. Xác nhận?
9. **F20 self-improvement:** đã chốt với F20 — improvement run đi thẳng `queue.Enqueue` (`imp:` task, TaskBudget riêng), không tạo work item; chỉ work item thường dùng `source='self_improvement'` nếu từ `fdef_` hợp lệ. Xác nhận?

## 16. Điểm chạm code (tham chiếu implement)

| File | Dùng cho |
|---|---|
| `internal/queue/scheduler.go:33-48,116-134` | `DispatchTask` fields; `Enqueue` (TaskID=run_id, MaxRetry 3) |
| `internal/router/http_router.go:83-126,127-283,423-474` | auth group; `/runs` idempotency + `DispatchTask` pattern; `/tasks/:id/cancel` |
| `internal/router/approval.go:52-140,243-380`; `decision_auth.go:83-97`; `approve.go` | approval create/decision; F5 routing/notifier/TTL; GateHook chèn sau persist; `AuthorizeDecision`; `EmitRunCancel` |
| `internal/capability/state.go:26-78`; `internal/approval/*.go`; `internal/budget/{task_budget,run_accounting}.go`; `internal/audit/ledger.go:16-43` | `capability.Approval`; store/escalation/notifier/policy; budget; audit Ledger |
| `cmd/gateway/nats_consumer.go:75-137`; `cmd/gateway/main.go:58-117,224-257`; `cmd/gatewayd/main.go:392-406` | chỗ thêm RunEventListener; Config + route/MCP wiring; mẫu ticker (F13 `internal/automation`) |
| `internal/router/mcp_tools.go:15-155,190-218`; `internal/router/policy_gate.go:49` | `MCPRegistry`, `MCPHandler`, `RegisterMCPToolRoutesWithPolicy`; `PolicyGate.Wrap` |
| `node-daemon/executors/sdlc.mjs`, `engine_matrix.mjs`, `node-daemon/daemon.mjs` | executor/engine hiện có; F16 không sửa sdlc; blueprint stage dùng cùng dispatch |
| `db/migrations/{0007_approvals,0015_automations}.sql`, `db/migrations/run.sh`; `tests/integration/load_bearing_rules_test.mjs` | schema/mẫu migration; R7 runner; F16-L1–L3 |

## 17. Tham chiếu

- Contract anchor: `docs/superpowers/specs/2026-12-21-aegis-software-factory-spec-index.md` §3.3–3.10 · Direction: `docs/architecture/aegis-software-factory-direction.md` §4.5, §5 (F16).
- Open Factory Spec v0.2.0: `SPEC.md` §5.3; `docs/blueprints.md`; `schemas/factory.schema.json#/$defs/blueprint*`; docs.warp.dev/factories/blueprints/gates · /factory-mcp · /factories/how-factories-work.
- F5: `docs/superpowers/specs/2026-09-07-aegis-f5-approval-design.md`; F13: `docs/superpowers/specs/2026-09-15-aegis-f13-automations-design.md`.
