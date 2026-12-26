# F19 — Integrations + Automations (event-driven) + Factory endpoints/MCP

> **Ngày:** 2026-12-21 · **Spec-Rev:** `2026-12-26` · **Impl-Rev:** `2026-12-26 (v1 + Δ1…Δ4)` · **Phase:** F19
> **✅ `F19-Δ4` (2026-12-26 · Thứ tự trả lời):** một trả lời đang chờ gửi lại sẽ giữ chân các trả lời sau của cùng work item. Trả lời đã `failed` hẳn thì không chặn nữa.
>
> **✅ `F19-Δ3` (2026-12-25 · Trả lời về nguồn và sửa webhook):**
> (a) `POST /api/v1/webhooks/:source[/:connection_id]` đăng ký **trước** nhóm bearer (trước đó mọi webhook trả 401); `source=approvals` chuyển tiếp cho F5.
> (b) Trả lời được suy ra từ `work_item_events` (không móc vào state machine): nhận việc, xong stage, cổng duyệt, câu hỏi, hoàn tất, hỏng/bị chặn/bị huỷ. Không kèm đầu ra của agent. Chỉ quét sự kiện 24 giờ gần nhất.
> (c) Gửi lại lỗi tạm thời tối đa 10 lần, giãn theo bình phương. Trả lời GitHub/Linear mang dấu `<!-- aegis:reply -->`; webhook do chính nó sinh ra bị bỏ qua (`own_reply`). Slack chưa có dấu này.
> (d) `AEGIS_INTEGRATION_API_BASE_URL` chỉ nhận địa chỉ loopback (dùng cho test). Giới hạn: chạy nhiều gateway có thể gửi trùng.
>
> **✅ Deltas đã implement (2026-12-23 · Pending Deltas: none):** `F19-Δ1` (Automation DX `D19.11`) · `F19-Δ2` (Safe Import/Clone Unpublished `D19.12`) — migration additive `0022_f17_f20_zite_deltas.sql`, không sửa `0020` đã ship (R7). Xem `docs/runbooks/F17-F20-deltas-handoff.md`.
> **Contract anchor:** [spec index](./2026-12-21-aegis-software-factory-spec-index.md) — D1–D7, §3; direction: [aegis-software-factory-direction.md](../../architecture/aegis-software-factory-direction.md)
> **Phụ thuộc:** F15 (`0016`), F16 (`0017`), F17 (`0018`), F13 (`0015`); F20 dùng lại PR event của F19
> **Migration:** `db/migrations/0020_automation_triggers.sql` (up-only, một transaction; **không sửa** `0015_automations.sql` — R7)
> **Chuẩn ngoài:** Open Factory Spec v0.2.0 — `automations/<name>/automation.md`, `webhooks/<name>.yaml`, `schemas/automation.schema.json`, `schemas/webhook.schema.json`
> **Code nền:** `internal/automation/*` · `internal/router/automation_routes.go` · `internal/approval/webhook_receiver.go` · `internal/router/http_router.go` · `internal/router/mcp_tools.go` · `internal/queue/scheduler.go`

## 0. TL;DR

- **Một cửa inbound:** `POST /api/v1/webhooks/{source}` → verify chữ ký trên raw body → ghi `integration_deliveries` (idempotent theo `(source, delivery_id)`) → ACK nhanh → xử lý async.
- **Adapter v1:** GitHub, Linear, Slack + custom webhook `webhooks/<name>.yaml`; GitLab, Microsoft Teams, Jira, Azure DevOps dùng chung interface (mở rộng v1.1, không chặn v1).
- **Open Factory Spec:** `automations/<name>/automation.md` được materialize thành hàng `automations` (mở rộng 0015) khi F15 apply definition. Filter AND; một event match **N** automation → **N** work item/run; cron dùng Redis occurrence lock sẵn có của F13.
- **Kết quả về nguồn** qua outbox `integration_replies` (comment/thread/reply); **merge notification** chỉ đóng work item khi `merged=true` (D7: không merge hộ, không cấp quyền merge).
- **Factory endpoints + MCP:** `POST /api/v1/factories/{id}/work-items` và 5 tool `aegis_factory_list`, `aegis_work_item_create|get|followup|hand_back` — contract khớp F15 §9/F16 §7–§8 (F15/F16 sở hữu handler; F19 không nhân đôi); `hand_back` = continue locally → hand back, cùng một `wi_`.

## 1. Mục tiêu, phạm vi, quyết định

### 1.1 Mục tiêu đo được

| # | Mục tiêu | Ngưỡng |
|---|---|---|
| M1 | GitHub `issue_labeled` khớp → work item `queued` | p95 ≤ 5s sau ACK (khi worker rảnh) |
| M2 | Replay cùng delivery / retry provider | 0 work item thêm; trả `status:duplicate` |
| M3 | Một event match 2 automation | đúng 2 work item độc lập, mỗi item 1 run riêng |
| M5 | Trả kết quả về thread nguồn | ≥ 99% reply `sent` trong 30s khi provider API up |
| M6 | Merge notification | `merged=true` → work item link `done`; `merged=false` → no-op |
| M7 | Remote agent MCP | create → get → followup → hand_back (continue locally) trên cùng `wi_` |

### 1.2 Trong / ngoài phạm vi (v1)

- **In:** (1) webhook ingress + delivery ledger + retry; (2) adapter GitHub/Linear/Slack (normalize, filter, reply, GitHub PR client); custom webhook đủ `authMode` token/url-token/signature; (3) mở rộng F13: `event`/`webhook`/`cron` trigger, filter evaluator, materialization, cron tick, manual fire, list API; (4) reply outbox + merge notification; (5) Factory endpoints + MCP contract (5 tool; F15/F16 sở hữu handler) + PolicyGate/contract tests.
- **Out:** OAuth/App installation flow thật (Slack app, GitHub App manifest, Linear OAuth) — v1 dùng webhook secret + token tĩnh trong secret store; event mapping của GitLab/Teams/Jira/Azure DevOps (v1.1); F16 state machine/blueprint, F17 worker model/skills/router, F18 scorers, F20 metrics/self-improvement/artifact store; console UI; đồng bộ 2 chiều (không tự sửa issue state ngoài adapter `Reply`); sắp xếp lại thứ tự event đến trễ.

### 1.3 Quyết định thiết kế (locked trong F19)

| ID | Quyết định | Enforced by |
|---|---|---|
| D19.1 | Webhook ingress (cùng F5 `approvals`) là các surface **duy nhất** ngoài bearer group — không thêm surface nào khác; auth = chữ ký theo source trên raw body. Sai chữ ký → 401, không parse, không tạo work item. | `tests/integration/webhook_signature_test.go` |
| D19.2 | Một event match **mọi** automation enabled (AND giữa các filter); mỗi match = 1 work item = 1 run; **không** first-match, không dedupe chéo automation. | `automation_fanout_test.go` |
| D19.3 | Idempotent theo `(source, delivery_id)` bằng `UNIQUE`; replay trả kết quả cũ, không tạo thêm gì. | `webhook_idempotency_test.go` |
| D19.4 | Automation materialize từ definition snapshot lúc F15 apply; apply mới chỉ ảnh hưởng event mới; work item đang chạy giữ snapshot của nó (D3). | `automation_materialize_test.go` |
| D19.5 | v1 adapter GitHub/Linear/Slack + custom webhook; provider khác cùng interface, trả `not_implemented` rõ ràng (không silent no-op). | `adapter_registry_test.go` |
| D19.6 | Reply outbox at-least-once, dedupe bằng `dedupe_key`; reply lỗi **không** chặn transition của work item. | `reply_outbox_test.go` |
| D19.7 | Chỉ `merged=true` mới transition `done`; unmerged close = no-op; không merge hộ, merge authority vẫn thuộc repo/branch protection. | `merge_notification_test.go` |
| D19.8 | Factory MCP tool: args/result khớp F15/F16; qua PolicyGate (R13) + workspace theo principal; tool **visible** trong `tools/list`. | `factory_mcp_policy_test.go` |
| D19.9 | *(Bổ sung 2026-12-22 — Microsoft Network/DB)* **Outbound Egress/DLP Gate & Workload Attribution:** mọi outbound call của adapter (`Reply`, GitHub PR/comment) phải qua `internal/redact` (chặn rò secret/PII) và gắn header/metadata truy vết (`X-AEGIS-Work-Item`, `X-AEGIS-Authority-Chain-Hash`). | `reply_egress_redaction_test.go` |
| D19.10 | *(Bổ sung 2026-12-22 — Microsoft Database)* **DB Admission Control & Per-Agent Session Attribution:** fan-out webhook/automation có trần đồng thời (`AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT`, default 20) + `statement_timeout` per-workspace để chống nghẽn PostgreSQL primary; mọi tx ghi DB set `SET LOCAL application_name = 'aegis:<source>:<id>'` và `SET LOCAL aegis.authority_chain = ...` để truy vết trực tiếp trong log Postgres. | `db_admission_control_test.go` |
| D19.11 | *(Bổ sung 2026-12-23 — Zite Automations)* **Automation DX (`test run`, `skip_reason`, `paused_connection`, `resume_from_stage`):** (a) `POST .../automations/{id}/fire` hỗ trợ `mode: "test"`, `use_last_delivery`, `sample_payload`, `skip_waits` (gắn cờ test, không tính vào metrics prod); (b) delivery/run bị bỏ qua phải ghi rõ `skip_reason` (`bot_filtered`, `label_mismatch`, `connection_missing`…); (c) mất credential/connection (từ F21 `org_connections`) chuyển automation sang `last_status='paused_connection'` (tự phục hồi khi reconnect + `Try again`); (d) retry work item hỗ trợ `resume_from_stage` tái sử dụng output stage đã `succeeded` (gắn nhãn `reused: true`). | `automation_dx_test.go` |
| D19.12 | *(Bổ sung 2026-12-23 — Zite Safe Clone/Import)* **Automation từ template/import mặc định `Unpublished`:** khi materialize automation từ bản import/clone Workspace hoặc Solution template mới (F15/F21), mọi hàng `automations` mặc định `enabled=false` và `last_status='unpublished'` cho tới khi admin xác nhận connections và bấm Publish tường minh — tránh tự bắn email/webhook ngoài ý muốn ngay khi vừa import. | `automation_safe_import_test.go` |

## 2. Open Factory Spec v0.2.0 — mapping (D1)

### 2.1 `automations/<name>/automation.md` → `automations`

| Field trong spec | Cột F19 | Quy tắc |
|---|---|---|
| `displayName` | `display_name` | optional; identity vẫn là `name` = tên thư mục |
| `enabled` | `enabled` | default `true` |
| `worker` | `target_worker` | default `foreman`; XOR `stage`; fire map → `start_stage` (§6.1) |
| `stage` | `target_stage` | tồn tại trong blueprint snapshot (F15/F16 validate); XOR `worker` + không override; fire → `start_stage` |
| `model`, `harness`, `runner`, `secrets`, `mcpServers`, `requiredRepos` | `target_overrides` JSONB | chuyển nguyên cho F16/F17 lúc dispatch; v1 validate kiểu, chưa enforce runner/network (F17) |
| `triggers[i].provider` / `.event` | `trigger_spec.provider` / `.event` | bắt buộc; derive `trigger_kind` (bảng dưới); mỗi trigger = 1 hàng `automations` (`trigger_index=i`) |
| `triggers[i].filter` | `trigger_spec.filter` | optional; validate theo cặp provider/event (§5.3) |
| `triggers[i].schedule` | `trigger_spec.schedule` | bắt buộc **iff** provider=`schedule` & event=`cron_fired`; UTC |
| body markdown | `task_template.prompt` | prompt cho foreman; nội dung event là **data không tin cậy** |
| `x-*` (spec cho phép) | `trigger_spec.x` | opaque, không đổi semantics; `x-aegis.*` optional (không có vẫn chạy default) |

| provider / event | `trigger_kind` | occurrence id |
|---|---|---|
| `schedule` / `cron_fired` | `cron` | `automation_id + ':' + scheduled_unix` (UTC) |
| `webhook` / `received` | `webhook` | `delivery_id` |
| github / linear / slack / … | `event` | `delivery_id` |
| legacy F13 (`interval_seconds > 0`, `factory_id NULL`) | `interval` | `OccurrenceID` — giữ nguyên |

**Bổ sung ngoài spec:** `x-aegis` không bắt buộc; F19 không thêm top-level key nào. `x-aegis.runnerLabels` / `x-aegis.budget` do F15/F17 xử lý; F19 chuyển opaque trong `target_overrides`. **Materialize:** upsert theo `(factory_id, name, trigger_index)`; hàng không còn trong snapshot → `enabled=false` (không xoá, giữ lịch sử). `trigger_kind` đã có từ 0015; 0020 chỉ nới CHECK thêm `cron`.

### 2.2 `webhooks/<name>.yaml` → verifier config

| Field | F19 |
|---|---|
| `authMode` | `token` (default) → `Authorization: Bearer`; `url-token` → `?token=`; `signature` → cần `signatureScheme` |
| `signatureScheme` | v1: `aegis-v1` (`X-AEGIS-Signature: v1=`), `github`, `standard-webhooks`, `stripe`, `sentry`, `pagerduty`, `vercel` |
| `secretName` | resolve secret ref (§5.1); value không bao giờ nằm trong definition/DB/log |
| `deliveryIdHeader` | header lấy delivery id; fallback `X-AEGIS-Delivery` → `sha256(body)`; cấm header credential (Auth/Cookie) |
| `enabled` | `false` → source trả `404 unknown_source` (không nhận delivery) |

**Gap D1 v1 (ghi rõ, xem §11):** tên alias cần provider lookup (`teams: [Engineering]`, `projects: [...]`) trả `deferred_resolution` + automation chưa match cho tới khi có ID; event ngoài catalogue §5.2 bị từ chối ở validate (`unsupported_event`) — cần lead chốt cách hiểu “100% tương thích”.

## 3. Kiến trúc & module layout

```text
POST /api/v1/webhooks/{source}  (app root, no bearer; verify signature on raw body)
  → integration_deliveries INSERT ON CONFLICT DO NOTHING → 202 → asynq task "integration:deliver"
      → Adapter.Verify/Normalize → resolve workspace + factory → match all enabled automations
      → per match: workitem.Service.Create (F16; idempotency "delivery:<dlv_id>:<automation_id>")
      → update delivery: matched_automation_ids, work_item_ids, process_status=done
work_item_events (F16) → ReplyFanout → integration_replies (outbox) → Adapter.Reply (comment/thread)
github.pull_request_closed (merged=true) → merge handler → F16 transition → done (work_item.completed)
F13 Tick (interval)  →  giữ nguyên;  F19 CronTick (cron) → occurrence lock → workitem.Service.Create
```

| Package / file mới | Trách nhiệm |
|---|---|
| `internal/factory/integration/verifier.go` | `Verifier` + HMAC schemes (cùng pattern `approval.WebhookVerifier`) |
| `internal/factory/integration/filter.go` | `Filter`, `Match`, `ValidateFilter` (AND/any-value/empty-wildcard/skip_bots) |
| `internal/factory/integration/deliveries.go` | `DeliveryStore` Postgres: insert-idempotent, mark, list, retention |
| `internal/factory/integration/reply.go` | outbox + dispatcher (`dedupe_key`, retry/backoff) |
| `internal/factory/integration/registry.go` | `Adapter` interface + registry (v1: github, linear, slack; planned: gitlab, teams, jira, azure_devops) |
| `internal/factory/integration/{github,linear,slack}/` | adapter impl; GitHub PR client cho F20 (`CreatePullRequest`, `RequestReviewers`, …) |
| `internal/automation/trigger.go` (+`cron.go`, `materialize.go`) | struct mở rộng, CronTick, materialize từ definition snapshot |
| `internal/router/factory_webhook_routes.go`, `factory_integration_routes.go` | webhook handler; GET automations/integrations (+ deliveries, fire) |
| MCP (F15/F16 sở hữu) | `mcp_factory.go` (`aegis_factory_list/validate`), `mcp_factory_tools.go` (4 tool work item) — F19 chỉ contract/policy test |
| `cmd/gatewayd/main.go` | wiring routes, asynq `integration:deliver`/`integration:reply`, cron tick |

**Interface chính (signature):**

```go
type Adapter interface {
    Source() string
    Verify(headers http.Header, rawBody []byte, secret []byte) bool
    Normalize(rawBody []byte) (Event, error) // không gọi network
    Reply(ctx context.Context, t ReplyTarget, m OutboundMessage) (externalRef string, err error)
}
type Event struct { Source, EventKind, Action, DeliveryID string; Data json.RawMessage; Thread *ReplyTarget }
type Filter map[string]any
func Match(provider, event string, f Filter, ev Event) (bool, error)
func ValidateFilter(provider, event string, f Filter) error
```

**Config/env** (`cmd/gatewayd/main.go`): `AEGIS_GITHUB_WEBHOOK_SECRET`, `AEGIS_LINEAR_WEBHOOK_SECRET`, `AEGIS_SLACK_SIGNING_SECRET`; `AEGIS_INTEGRATION_SECRETS_FILE` (YAML `workspaces.<ws>.<name>: <secret|env:VAR>`); `AEGIS_GITHUB_TOKEN` (outbound), `AEGIS_LINEAR_API_KEY`, `AEGIS_SLACK_BOT_TOKEN`; `AEGIS_INTEGRATION_RETENTION_DAYS` (default 30); `AEGIS_PUBLIC_BASE_URL` (webhook URL trong `GET integrations`); `AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT` (default 20, admission control chống bão DB); `AEGIS_INTEGRATION_DB_TIMEOUT_MS` (default 5000). Secret không lưu DB, không log.

## 4. Data model — `0020_automation_triggers.sql`

```sql
-- 0020_automation_triggers.sql (up-only, 1 transaction). KHÔNG sửa 0015 (R7).
-- 0016 factories / 0017 work_items chạy trước theo thứ tự phase F15 → F16 → F19.
ALTER TABLE automations
  ADD COLUMN IF NOT EXISTS factory_id             TEXT,
  ADD COLUMN IF NOT EXISTS name                   TEXT,
  ADD COLUMN IF NOT EXISTS display_name           TEXT,
  ADD COLUMN IF NOT EXISTS trigger_index          SMALLINT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS trigger_spec           JSONB NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN IF NOT EXISTS target_worker          TEXT,
  ADD COLUMN IF NOT EXISTS target_stage           TEXT,
  ADD COLUMN IF NOT EXISTS target_overrides       JSONB NOT NULL DEFAULT '{}'::jsonb,
  ADD COLUMN IF NOT EXISTS definition_snapshot_id TEXT,
  ADD COLUMN IF NOT EXISTS last_status            TEXT,
  ADD COLUMN IF NOT EXISTS last_error             TEXT;
ALTER TABLE automations
  ADD CONSTRAINT automations_factory_fk FOREIGN KEY (factory_id) REFERENCES factories(id) ON DELETE CASCADE,
  ADD CONSTRAINT automations_definition_fk FOREIGN KEY (definition_snapshot_id) REFERENCES factory_definitions(id) ON DELETE SET NULL;
ALTER TABLE automations DROP CONSTRAINT IF EXISTS automations_trigger_kind_check;
ALTER TABLE automations ADD CONSTRAINT automations_trigger_kind_check
  CHECK (trigger_kind IN ('interval','cron','event','webhook'));  -- 'cron' là bổ sung
CREATE UNIQUE INDEX IF NOT EXISTS automations_factory_name_trigger_uidx
  ON automations (factory_id, name, trigger_index) WHERE factory_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS automations_factory_trigger_idx ON automations (factory_id, enabled, trigger_kind);
CREATE TABLE IF NOT EXISTS integration_deliveries (
  id                     TEXT PRIMARY KEY,          -- dlv_<ULID>
  source                 TEXT NOT NULL,             -- github|linear|slack|<webhook-name>
  delivery_id            TEXT NOT NULL,             -- X-GitHub-Delivery | body.webhookId | event_id | …
  workspace_id           TEXT,                      -- NULL khi chữ ký chưa verify
  factory_id             TEXT,                      -- factory của match đầu tiên (NULL nếu ignored)
  event_kind             TEXT NOT NULL DEFAULT '',  -- canonical, vd github.pull_request_opened
  action                 TEXT NOT NULL DEFAULT '',
  signature_ok           BOOLEAN NOT NULL,
  received_at            TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  payload_sha256         TEXT NOT NULL,
  payload                JSONB,                     -- NULL nếu signature_ok=false
  process_status         TEXT NOT NULL DEFAULT 'accepted'
    CHECK (process_status IN ('accepted','matched','dispatched','done','ignored','failed','rejected')),
  processed              BOOLEAN NOT NULL DEFAULT FALSE,
  processed_at           TIMESTAMPTZ,
  attempts               INT NOT NULL DEFAULT 0,
  error                  TEXT,
  matched_automation_ids JSONB NOT NULL DEFAULT '[]'::jsonb,
  work_item_id           TEXT,                      -- work item đầu tiên (tiện tra cứu)
  work_item_ids          JSONB NOT NULL DEFAULT '[]'::jsonb,
  UNIQUE (source, delivery_id)
);
CREATE INDEX IF NOT EXISTS integration_deliveries_factory_idx ON integration_deliveries (factory_id, received_at DESC);
CREATE INDEX IF NOT EXISTS integration_deliveries_pending_idx ON integration_deliveries (process_status) WHERE processed = FALSE;
CREATE INDEX IF NOT EXISTS integration_deliveries_retention_idx ON integration_deliveries (received_at);
-- BỔ SUNG ngoài danh sách tối thiểu của anchor: outbox reply bền vững.
CREATE TABLE IF NOT EXISTS integration_replies (
  id           TEXT PRIMARY KEY,                    -- rpl_<ULID>
  work_item_id TEXT NOT NULL,
  source       TEXT NOT NULL,
  kind         TEXT NOT NULL,                       -- ack|progress|question|result|error
  dedupe_key   TEXT NOT NULL,                       -- wi + event_seq + kind
  target_ref   JSONB NOT NULL,                      -- {repo,number} | {issue} | {channel,thread_ts}
  body         TEXT NOT NULL,
  state        TEXT NOT NULL DEFAULT 'pending' CHECK (state IN ('pending','sent','failed','skipped')),
  attempts     INT NOT NULL DEFAULT 0,
  external_ref TEXT,
  last_error   TEXT,
  created_at   TIMESTAMPTZ NOT NULL DEFAULT NOW(),
  sent_at      TIMESTAMPTZ,
  UNIQUE (dedupe_key)
);
CREATE INDEX IF NOT EXISTS integration_replies_pending_idx ON integration_replies (state, created_at) WHERE state = 'pending';
```

**Ghi chú:** `work_item_id(s)` là soft link (không FK) để giữ lịch sử khi work item bị xoá. `automations.trigger_spec` ví dụ:

```json
{"provider":"github","event":"issue_labeled","filter":{"repos":["acme-eng/storefront"],"labels":{"in":["factory-ready"]},"skip_bots":"all"}}
{"provider":"webhook","event":"received","filter":{"webhook_ids":["sentry"],"payload":{"action":["opened"],"pull_request":{"draft":[false]}}}}
{"provider":"schedule","event":"cron_fired","schedule":{"name":"nightly","cron":"0 2 * * *"}}
```

**Delivery state:** `accepted → matched → dispatched → done`; `ignored` (no match / ping / unmerged close); `failed` (sau 3 retry); `rejected` (sai chữ ký — `signature_ok=false`, payload NULL). `processed=true` khi terminal. Cột `work_item_id` = phần tử đầu của `work_item_ids`. Retention: job `integration:retention` xoá `received_at < now() - N days`, giữ `signature_ok=false` tối thiểu 7 ngày (audit).

## 5. Webhook contract

### 5.1 Route, thứ tự, giới hạn

- `POST /api/v1/webhooks/{source}` mount trên `app` (ngoài bearer group), cùng chỗ F5 `POST /api/v1/webhooks/approvals` (`internal/router/http_router.go:482-486`, `internal/approval/webhook_receiver.go:21-65`). Register sau `RegisterRoutes`; handler trả `404 unknown_source` nếu `source == "approvals"`; test phải chứng minh route F5 không bị shadow. `source` hợp lệ: `github|linear|slack` hoặc tên file `webhooks/<name>.yaml` (regex `^[a-z0-9][a-z0-9_-]{1,40}$`, không đụng `approvals`).
- Đọc raw body (`c.Body()`) **trước** khi parse; max **1 MiB** (413). Verify trên raw bytes. ACK < 3s (Slack window); xử lý async bằng asynq task `integration:deliver` (register trong `cmd/gatewayd/main.go` cạnh dispatch worker). Rate-limit theo source/IP (token bucket, dùng middleware hiện có) → 429 `rate_limited`.
- Slack `url_verification` → 200 `{"challenge":"…"}`; GitHub `ping` → 200 `{"status":"pong"}`.
- **Secret**: resolve theo `(workspace, source)` — (1) file `AEGIS_INTEGRATION_SECRETS_FILE` (`workspaces.<ws>.<name>`), (2) built-in env `AEGIS_GITHUB_WEBHOOK_SECRET` / `AEGIS_LINEAR_WEBHOOK_SECRET` / `AEGIS_SLACK_SIGNING_SECRET`, (3) custom `webhooks/<name>.yaml` `secretName` → env `AEGIS_SECRET_<secretName>`. Thiếu secret → 503 `secret_unconfigured` (fail closed, **không** dev default như `sharedSecret`). Hot-reload file theo mtime (TTL 30s). `GET integrations` chỉ trả `secret_configured: bool`.

| source | header chữ ký | thuật toán | delivery_id | secret mặc định |
|---|---|---|---|---|
| `github` | `X-Hub-Signature-256: sha256=<hex>` | HMAC-SHA256(raw body) | `X-GitHub-Delivery` | `AEGIS_GITHUB_WEBHOOK_SECRET` |
| `linear` | `Linear-Signature: <hex>` | HMAC-SHA256(raw body); `webhookTimestamp` lệch ≤ 60s | `body.webhookId` (fallback `Linear-Delivery`) | `AEGIS_LINEAR_WEBHOOK_SECRET` |
| `slack` | `X-Slack-Signature: v0=<hex>` | HMAC-SHA256(`v0:{ts}:{rawBody}`); ts lệch ≤ 300s | `body.event_id` | `AEGIS_SLACK_SIGNING_SECRET` |
| custom `<name>` | theo `webhooks/<name>.yaml` | token / url-token / signature scheme | `deliveryIdHeader` → `X-AEGIS-Delivery` → sha256(body) | `secretName` |

Verify theo pattern `approval.WebhookVerifier` (`internal/approval/notifier.go:60-73`): HMAC-SHA256 + `hmac.Equal` + tiền tố version. F19 dùng verifier riêng (`integration/verifier.go`) vì header/format khác provider; không dùng lại type F5. Thiếu chữ ký → 401 `missing_signature`; sai → 401 `bad_signature` + ghi delivery `signature_ok=false, process_status='rejected'` (payload NULL, chỉ hash).

**Workspace/factory resolution:** candidate = workspace có factory active definition bật integration/source tương ứng (GitHub: repo; Linear: team; Slack: team_id). Verify secret của candidate; đúng **một** → proceed; **nhiều** → 409 `ambiguous_workspace` (không đoán); hint `?workspace_id=ws_…` chỉ thu hẹp candidate, không thay verify. Trong workspace, automation của mọi factory match đều fire; `deliveries.factory_id` = factory của match đầu tiên (mỗi work item dùng factory của automation nó).

### 5.2 Event catalogue v1 (canonical `event_kind` = `<source>.<event>`)

| provider | event canonical | filter keys v1 |
|---|---|---|
| github | `issue_created`, `issue_labeled`, `issue_assigned`, `issue_comment_created`, `pull_request_opened`, `pull_request_reopened`, `pull_request_synchronize`, `pull_request_ready_for_review`, `pull_request_labeled`, `pull_request_assigned`, `pull_request_review_requested`, `pull_request_review_submitted`, `pull_request_closed` (unmerged), `pull_request_merged` (merged), `push`, `workflow_run_completed`, `check_suite_completed`, `commit_status` | `repos`*, `branches`, `base_branches`, `paths`, `labels`, `authors`, `assignees`, `reviewers`, `review_states`, `workflows`, `conclusions`, `states`, `contexts`, `keywords`, `skip_bots` |
| linear | `issue_created`, `issue_labeled`, `issue_assigned`, `issue_state_changed`, `comment_created`, `agent_session_created` | `team_ids` (`teams`), `project_ids` (`projects`), `labels`, `state_ids` (`states`), `assignee_ids`, `creator_ids`, `mentioned_user_ids`, `issue_ids` (`issues`), `keywords` |
| slack | `app_mentioned`, `message_dm`, `message_channel`, `reaction_added`, `member_joined_channel` | `channels`, `authors`, `keywords`, `emojis`, `members` |
| webhook | `received` | `webhook_ids` (đúng 1 tên webhook), `payload` (JSON pattern) |
| schedule | `cron_fired` | `schedule` (timezone optional, default `UTC`; không filter) |
| db_change *(F21)* | `record_inserted`, `record_updated`, `record_deleted` | `table`, `fields_changed`, `op` (đọc từ `ws_change_outbox` của F21) |

*`repos` bắt buộc với mọi GitHub event. Raw→canonical: GitHub `issues.opened→issue_created`, `issues.labeled→issue_labeled`, `pull_request.opened→pull_request_opened`, `pull_request.closed` + `merged`→`pull_request_merged`/`pull_request_closed`, `pull_request_review.submitted→pull_request_review_submitted`, `issue_comment.created→issue_comment_created`, `workflow_run.completed→workflow_run_completed`, `status→commit_status`; Linear `type:Issue|Comment` + `action`; Slack `event.type`. F20 đọc `integration_deliveries` (mọi delivery kể cả không match automation đều có dòng).

### 5.3 Filter semantics (normative)

1. **AND giữa các key**: mọi key trong `filter` phải match. **Any-value**: list/`in` match nếu ít nhất một giá trị của event thuộc list.
2. Matcher: plain list = `in`; object `{in:[…]}` (any), `{not_in:[…]}` (none), `{exists:bool}`; riêng `payload` hỗ trợ `contains` (case-sensitive). Value vừa có trong `in` vừa trong `not_in` → lỗi validate `conflicting_matcher`.
3. Omitted / `null` / `[]` / `{}` → **không hạn chế** (wildcard). Ngoại lệ: GitHub `skip_bots` mặc định `all`.
4. GitHub `skip_bots ∈ {all,self,none}` (scalar). `all`: bỏ sender `type=="Bot"` hoặc login kết thúc `[bot]`; `self`: bỏ bot của chính factory; `none`: không bỏ. Bot check **trước** filter.
5. `labels` trên `issue_labeled`: `in` xét nhãn **mới thêm**, `not_in` xét bộ nhãn hiện tại; event khác xét hiện tại. `keywords` = substring case-insensitive (không regex).
6. Custom webhook `payload`: nested object theo path; leaf nhận list/`{in,not_in,exists,contains}`; `webhook_ids` phải đúng 1 tên = source. `filter` không phải access control.
7. Key/operator/provider-event lạ → **từ chối ở validate** (`unknown_filter_key`, `bad_matcher`, `unsupported_event`), không silently pass.

| Ví dụ (event `issue_labeled`) | Kết quả |
|---|---|
| `repos:[a/b]`, `labels:{in:[factory-ready]}`; nhãn `[factory-ready,bug]` | match |
| sender là bot, `skip_bots` omitted | bỏ qua event |

### 5.4 Delivery pipeline & idempotency

1. Read raw → resolve source/secret → verify. Fail → insert `rejected` (nếu resolve được source) → 401.
2. Parse tối thiểu (delivery_id, provider event, payload) → 400 `invalid_payload` nếu thiếu; insert `integration_deliveries` `ON CONFLICT (source, delivery_id) DO NOTHING`. **Conflict** → 200 `{"status":"duplicate","delivery_id":…,"process_status":…,"work_item_ids":[…]}`; nếu bản cũ `failed` và `attempts<3` thì re-enqueue.
3. Insert mới → 202 `{"status":"accepted","delivery_id":…}` → asynq `integration:deliver` (max retry 3, backoff 1m/5m/30m).
4. Worker: normalize → resolve → match automation (enabled, đúng factory/source) → sort ổn định theo `automation_id`, mỗi match tạo work item với idempotency key `delivery:<delivery_row_id>:<automation_id>` → append `work_item_ids`, `matched_automation_ids`; `process_status`: `matched → dispatched → done` (`attempts++` mỗi lần chạy). Match fail → `failed` + `error` + audit; không tự disable automation, người xử lý qua deliveries API.
5. Không match / ping / unmerged close → `ignored`, `processed=true`, 0 work item. Một event match N automation → N work item, N foreman run (D19.2).

## 6. API contract

### 6.1 `POST /api/v1/factories/{id}/work-items` — contract chung (F16 sở hữu route/handler)

**Chủ sở hữu:** F16 §7.1 (`internal/router/work_item_routes.go`). F19 **không** định nghĩa lại route; contract dưới đây trích đúng F16 §7.1 để F19/event/automation gọi cùng `workitem.Service.Create`: body `{title, body, source?, source_ref? (JSON object), definition_snapshot_id?, start_stage?, budget_usd?, idempotency_key?}`. Header `Idempotency-Key` và/hoặc body `idempotency_key` (cả hai phải khớp); **DB unique `(factory_id, idempotency_key)`** (F16 §9, không dùng `idempotency.Reserve`); replay → `200` + `idempotent_replay:true`, không thêm event/audit. `source` mặc định `api`, allowlist F16: `api|mcp|github|linear|slack|webhook|automation|cron|self_improvement|benchmark`. `budget_usd` > 0 hoặc default `x-aegis.budget.maxUsdPerTask`; thiếu → 400 `budget_required`. `definition_snapshot_id` vắng → active `factories.definition_id`; sai factory → 422 `definition_snapshot_mismatch`; `start_stage` lạ → 422 `unknown_stage`. Lỗi F16: `{"error":"…","code":"…"}`; khác workspace → 404 `factory_not_found`.

```json
POST /api/v1/factories/fac_01J.../work-items   Idempotency-Key: 7f3c…
{"title":"Fix flaky checkout test","body":"Investigate and fix …","source":"github",
 "source_ref":{"provider":"github","repo":"acme-eng/storefront","number":123,"kind":"issue","url":"https://github.com/acme-eng/storefront/issues/123"},
 "start_stage":"implement","budget_usd":2.5,"idempotency_key":"7f3c…"}
→ 201 {"id":"wi_01J…","factory_id":"fac_01J…","workspace_id":"ws_…","definition_snapshot_id":"fdef_…",
 "state":"queued","current_stage":null,"source":"github","budget_task_id":"tsk_…","budget_limit_tenths":2500,"created_at":"…"}
```

| Field | Bắt buộc | Ghi chú |
|---|---|---|
| `title`, `body` | yes | F16 bắt buộc cả hai; title ≤ 200 ký tự, body ≤ 64 KiB |
| `source` | no (`api`) | allowlist F16 ở trên; F19 dùng `github|linear|slack|webhook|cron|automation` |
| `source_ref` | no | **JSON object** canonical §6.4; F19 dùng reply/merge-link + attribution; ≤ 8 KiB (F16 lưu nguyên, không validate key ngoài object) |
| `definition_snapshot_id` | no | default active definition; F19 truyền snapshot của automation lúc fire (D3) |
| `start_stage` | no | điểm vào duy nhất (F16); F19 map `target_stage`/`target_worker` → `start_stage` (dưới) |
| `budget_usd` | no* | *F16 default `x-aegis.budget.maxUsdPerTask`; F19 truyền override của automation nếu có |
| `idempotency_key` | no | F19 **luôn** truyền `delivery:<dlv_id>:<automation_id>` (per-match) |

**Map target → F16 (F16 không có `start_worker`):** `target_stage` → `start_stage`; `target_worker=foreman` (mặc định) → bỏ trống `start_stage`; worker khác → `start_stage` = stage **đầu tiên theo document order** có `worker == target_worker`, không có → validate `automation_worker_no_stage` (cùng quy ước F18).

### 6.2 `GET /api/v1/factories/{id}/automations`

Query `enabled`, `trigger_kind`, `limit` (default 50, max 200), `cursor`. Trả **mọi hàng** `automations` của factory (kể cả legacy), sort `created_at, automation_id`; `next_due_at` chỉ có cho `cron` (tính từ cron UTC), null cho event/webhook. Response: `{items:[{automation_id,name,display_name,trigger_index,enabled,trigger_kind,trigger_spec,target_worker,target_stage,target_overrides,definition_snapshot_id,last_run_id,last_status,last_fired_at,next_due_at}],next_cursor}`.

### 6.3 `GET /api/v1/factories/{id}/integrations`

Derive từ active definition snapshot (F15): `integrations[]` + `codeForges[]` + `webhooks/*.yaml`; cộng presence secret (không lộ value) + last delivery. Response `{items:[{provider,configured,secret_configured,webhook_path,webhook_url?,events[],enabled_automations,last_delivery:{delivery_id,event_kind,signature_ok,received_at,process_status},custom_webhooks:[{name,auth_mode,signature_scheme,enabled}]}]}`. Provider chưa hỗ trợ (gitlab/teams/jira/azure_devops) trả `configured:false, status:"planned"`.

### 6.4 Bổ sung route (ngoài bảng anchor — nêu rõ là bổ sung)

- `GET /api/v1/factories/{id}/integrations/deliveries?source=&status=&since=&limit=` — delivery ledger (bỏ `payload`; `include_payload=true` chỉ admin, đã redact); trả `{items:[{id,source,delivery_id,event_kind,signature_ok,received_at,processed,process_status,work_item_id,work_item_ids,error}],next_cursor}`.
- `POST /api/v1/factories/{id}/automations/{automation_id}/fire` — test fire thủ công (enabled only; body `{delivery_key?, mode?: "live"|"test", use_last_delivery?: bool, sample_payload?: object, skip_waits?: bool, resume_from_stage?: string}`); synthetic delivery id `manual:<automation_id>:<key|ulid>`; khi `use_last_delivery=true` tự lấy payload của delivery thật gần nhất; `mode="test"` bỏ qua tính vào metrics sản xuất F20 và đánh dấu `is_test=true` (cảnh báo UI: có thể tác động dữ liệu thật trừ khi chạy `readonly`). Trả `{fired:1,work_item_ids:[…],mode,reused_stages?:[]}` hoặc `{fired:0}` khi trùng. 404 automation ngoài factory; 409 disabled.
- **Outbound Webhooks (n8n / Make / Zapier):** xem F21 §5.4 (`outbound_webhooks` ký HMAC `X-AEGIS-Signature: v1=`, chặn SSRF). F19 không tự viết 60+ native connector trong v1; các nền tảng automation ngoài nối vào qua `POST /api/v1/webhooks/{source}` và nhận event ra qua F21 outbound webhook.
- F13 routes `/api/v1/automations*` (`internal/router/automation_routes.go`) **giữ nguyên**, không đổi contract.

**Source/source_ref canonical (JSON object — `work_items.source_ref`):** `github` `{"provider":"github","repo":"owner/repo","number":123,"kind":"issue|pr","url":"…"}` · `linear` `{"provider":"linear","issue_id":"…","identifier":"ENG-42","team_id":"…","url":"…"}` · `slack` `{"provider":"slack","channel":"C…","thread_ts":"…","team_id":"…"}` · `webhook` `{"provider":"webhook","name":"sentry","delivery_id":"…"}` · `cron` `{"provider":"cron","automation_id":"aut_…","occurrence":"…"}` · `api|mcp` object tuỳ caller. F19 đính kèm `automation_id`, `automation_name`, `trigger_index`, `delivery_id` vào object nguồn (attribution; F16 lưu nguyên JSONB). Adapter reply chỉ hỗ trợ `github|linear|slack`; còn lại `skipped`.

### 6.5 Ma trận lỗi

| Tình huống | HTTP | `error` |
|---|---|---|
| webhook thiếu / sai chữ ký | 401 | `missing_signature` / `bad_signature` |
| secret chưa cấu hình | 503 | `secret_unconfigured` |
| source không biết / webhook disabled | 404 | `unknown_source` |
| candidate workspace mơ hồ | 409 | `ambiguous_workspace` |
| body > 1 MiB | 413 | `payload_too_large` |
| JSON hỏng / thiếu delivery_id hoặc event | 400 | `invalid_payload` |
| delivery trùng | 200 | `status:"duplicate"` |
| không automation match (kể cả unmerged close) | 202 → `ignored` | — |
| dispatch thất bại sau 3 retry | delivery `failed` + audit | `delivery_failed` |
| thiếu `title`/`body` / field sai | 400 | `invalid_request` / `body_required` (followup) |
| thiếu `budget_usd` / ≤ 0 | 400 | `budget_required` |
| factory không tồn tại / khác workspace | 404 | `factory_not_found` |
| snapshot khác factory / `start_stage` lạ | 422 | `definition_snapshot_mismatch` / `unknown_stage` |
| work item không tồn tại | 404 | `work_item_not_found` |
| followup khi cancelled/failed | 409 | `work_item_closed` |
| cancel khi done/failed | 409 | `work_item_terminal` |
| hand_back thiếu `note` / state busy-gate-closed | 400 / 409 | `note_required` / `work_item_busy`·`gate_pending`·`work_item_closed` |
| PolicyGate `deny` / `ask` | 403 / 202 | `policy_deny` / `{approval_id,state,tool}` (R13) |

### 6.6 Factory MCP tools (visible trong `tools/list`) — contract khớp F15/F16

**Chủ sở hữu handler:** F15 sở hữu `aegis_factory_list` (+`aegis_factory_validate`; `mcp_factory.go`), F16 sở hữu 4 tool work item (`internal/router/mcp_factory_tools.go`, F16 §8). F19 **không nhân đôi handler**: F19 chốt contract tích hợp + test xuyên suốt (args/result dưới đây trích đúng F16 §8 / F15 §9). Mọi tool visible trong `MCPRegistry` (`internal/router/mcp_tools.go`), qua `GET /mcp/tools` + `POST /mcp/tools/:name` (auth + PolicyGate R13: allow → chạy, ask → 202 approval, deny → 403); workspace lấy từ principal (F16), không từ args.

| Tool | Args (required; optional) | Kết quả |
|---|---|---|
| `aegis_factory_list` | `{workspace_id?, limit?, cursor?}` | shape `GET /api/v1/factories`: `{items:[FactorySummary], next_cursor?}` (F15) |
| `aegis_work_item_create` | `{factory_id,title,body}`; opt `source,source_ref,definition_snapshot_id,budget_usd,start_stage,idempotency_key` | như 201 §6.1 (replay 200 `idempotent_replay`) |
| `aegis_work_item_get` | `{work_item_id}`; opt `after_seq` | `{work_item, events, open_gates}` |
| `aegis_work_item_followup` | `{work_item_id,body}`; opt `budget_usd` | 202 `{accepted:true,work_item_id,state,message_id,event_seq}` |
| `aegis_work_item_hand_back` | `{work_item_id,note}`; opt `branch,pr_url,head_sha` | `{work_item_id,state:"running",event_seq,message_id}` |

- `aegis_work_item_followup` (F16 §7.3): body ≤ 32 KiB; `awaiting_human|blocked→running`; `done→running` (reopen); `queued|running|awaiting_gate` chỉ append message (gate vẫn cần approval); `cancelled|failed` → 409 `work_item_closed`; `budget_usd` chỉ nâng trần.
- `aegis_work_item_hand_back` = hand-back của F16 (chi tiết §7.4): `awaiting_human|blocked|done→running`; `queued|running` → 409 `work_item_busy`; `awaiting_gate` → 409 `gate_pending`; closed → 409 `work_item_closed`; không tự chọn stage/quyết gate.

## 7. Luồng xử lý

### 7.1 Inbound: event → work item
`verify → insert(delivery) → 202 → worker normalize → resolve → filter match (AND) → mọi automation khớp → workitem.Create(F16 §7.1, idempotency_key `delivery:<dlv_id>:<automation_id>`) → cập nhật delivery → audit`. Work item mới: `state=queued`, `source` + `source_ref` object (kèm `automation_id`, `automation_name`, `trigger_index`, `delivery_id`), `definition_snapshot_id` = snapshot lúc fire (D3); event `work_item.created` payload theo F16 `{factory_id, definition_snapshot_id, source, source_ref}`; foreman nhận prompt automation + event context (title/body/labels/repo/link). Event lạ/không match → `ignored`, log mà không tạo gì; F16 4xx (`budget_required`, `definition_snapshot_mismatch`…) → delivery `failed` + audit.

### 7.2 Trả kết quả về nguồn (reply fan-out)
F16 phát `work_item_events` (hook đồng bộ hoặc poll bù). `ReplyFanout` map: `work_item.created→ack`, `stage.completed→progress`, `gate.opened→question`, `work_item.completed→result`, `work_item.failed→error`, `work_item.cancelled→result`. `dedupe_key = wi:<id>:<event_seq>:<kind>` → `INSERT integration_replies ON CONFLICT DO NOTHING` → dispatcher gửi lại (worker `integration:reply`, max 5, backoff 30s→30m; 5xx/429 retry, 4xx permanent → `failed`). Trước khi gọi `Adapter.Reply`, body đi qua `internal/redact` (chặn rò secret/credential/nội dung nhạy cảm ra issue/PR/Slack bên ngoài) và gắn metadata truy vết `work_item_id` + hash `authority_chain` (D19.9). Chỉ work item có `source ∈ {github,linear,slack}` và `source_ref` parse được mới reply; còn lại `skipped`. Reply không bao giờ chặn transition (D19.6).

### 7.3 Merge notification
`github.pull_request_closed` (merged=true → `github.pull_request_merged`; false → `pull_request_closed`) → `merge.go`. Resolve work item theo thứ tự: (1) artifact `kind='pr_link'` (F20; meta `{url,repo,number,branch,head_sha}`), (2) branch `aegis/wi_<id>`, (3) PR body trailer `AEGIS-Work-Item: wi_…`, (4) `work_items.source='github'` + `source_ref->>'repo'`/`->>'number'` (hoặc `result->>'pr_url'` = PR URL). Khớp đúng 1 → gọi F16 `workitem.Service.OnMergeNotification(ctx, MergeNotification{WorkItemID, Repo, PRURL, PRNumber, MergeCommitSHA})` (F16 §7.5): F16 lo transition `done` + `work_item.completed{reason:"merge_notified"}` + cancel run/gates + audit. F16 `ErrNotFound`/không khớp → `ignored`; nhiều candidate → `ignored` + `error="ambiguous_work_item"` + audit warning; đã `done` → no-op. Unmerged close = no-op (không cancel). **Không merge hộ** — D7.

### 7.4 Remote agent hand-back (Factory MCP)
**Continue locally** = đọc context bằng `aegis_work_item_get` + `GET /api/v1/work-items/{id}/messages` (F16 §7.2) + events; không có event pickup, không pause/lock run. **Hand back** = `aegis_work_item_hand_back {work_item_id, note, branch?, pr_url?, head_sha?}` → F16 append message `message_kind=handoff`, phát `work_item.handoff{direction:"to_factory",note,branch,pr_url,head_sha,from_state}`, transition `running`, cập nhật `result.pr_url`, driver chạy foreman turn với note; F16 trả `{work_item_id,state:"running",event_seq,message_id}`. Allowed: `awaiting_human`, `blocked`, `done` (reopen); `queued`/`running` → 409 `work_item_busy`; `awaiting_gate` → 409 `gate_pending`; `cancelled`/`failed` → 409 `work_item_closed`; thiếu `note` → 400 `note_required`. Không tạo `wi_` mới, không tự chọn stage/quyết gate, không đổi `source`.

### 7.5 Cron / interval scheduling (mở rộng F13)
- `internal/automation.Tick` (**interval**) giữ nguyên: `DueForFire`, `OccurrenceID` bucket, `fireAutomation` → `queue.Enqueue(DispatchTask)` (`internal/automation/fire.go:13-31`; `internal/queue/scheduler.go:33-48`).
- Thêm `CronTick(ctx, store, create, locker, now)`: đọc rows `trigger_kind='cron' AND enabled`, parse `trigger_spec.schedule.cron` (UTF-8 UTC; `robfig/cron/v3` đã có trong go.mod — hỗ trợ descriptor `@daily`, `@every`), occurrence = `id + ':' + next_scheduled_unix ≤ now`; acquire `locker.Acquire("aegis:auto:occ:"+occ, ttl)` (cùng namespace F13, `internal/automation/lock.go:39-41`); DB backstop: `UPDATE automations SET last_occurrence=$occ … WHERE id=$id AND last_occurrence IS DISTINCT FROM $occ`. Tick trễ → bỏ qua, **không bù**; tick mỗi phút trong goroutine hiện có (`cmd/gatewayd/main.go:388-406`).
- Factory automation fire → `workitem.Service.Create` (nguồn `cron`, `source_ref` `{provider:"cron",automation_id,occurrence}`) — không gọi thẳng DispatchTask; stage run vẫn vào `queue.Enqueue` qua F16/F17 (invariant §3.10.1). Legacy interval vẫn dùng `DispatchTask` như cũ.

### 7.6 Audit, DB Admission Control & Legacy Intake Pattern
Audit `audit.Ledger.Append` (`internal/audit/ledger.go`): `integration.webhook.received` (ok/rejected), `integration.delivery.matched|done|failed`, `integration.reply.sent|failed`, `automation.fire`, `factory.work_item.merged`; `principal_id` = `usr_webhook` (delivery) / `usr_automation` (fire), `task_id` = `wi:<id>` hoặc `auto:<automation_id>`. Prometheus counters: `aegis_integration_deliveries_total{source,status}`, `aegis_integration_replies_total{source,result}`, `aegis_automation_fires_total{kind,result}`, `aegis_integration_admission_throttled_total{workspace}`.

- **DB Admission Control & Session Attribution (D19.10):** worker `integration:deliver` và `CronTick` dùng semaphore giới hạn đồng thời theo workspace (`AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT`) để tránh bão `workitem.Create` làm nghẽn PostgreSQL primary; vượt ngưỡng → defer/re-enqueue backoff (không drop delivery). Mọi transaction ghi từ F19 set `SET LOCAL application_name = 'aegis:f19:<source>:<delivery_or_auto_id>'` và `SET LOCAL aegis.authority_chain = '<chain>'` + `statement_timeout = AEGIS_INTEGRATION_DB_TIMEOUT_MS` để truy vết 100% thao tác ghi ở tầng Postgres.
- **Kết nối hệ thống cũ (Legacy Intake Pattern — tham khảo Azure Catalyst):** các hệ thống nội bộ cũ (.NET/Java/ERP trong trung tâm dữ liệu riêng) kết nối vào AEGIS thông qua `webhooks/<legacy-name>.yaml` (`authMode: signature`, `signatureScheme: aegis-v1`, chỉ outbound từ mạng nội bộ tới Gateway) kết hợp blueprint khảo sát phụ thuộc/lập kế hoạch hiện đại hóa — không cần mở cổng inbound vào hệ thống cũ.

## 8. Test plan

| Nhóm | Test (file dự kiến) | Nội dung |
|---|---|---|
| Verifier | `internal/factory/integration/verifier_test.go` | GitHub sha256 đúng/sai/thiếu; Slack v0 + timestamp skew; Linear; token/url-token; so sánh constant-time; secret resolution |
| Filter | `internal/factory/integration/filter_test.go` | AND, any-value, empty-wildcard, in∩not_in, skip_bots all/self/none, labels not_in, payload nested, unknown key |
| Adapter | `.../github/adapter_test.go`, `linear/`, `slack/` | fixture payload → canonical event; PR merged vs closed; review requested/submitted; Slack event_id; comment |
| Cron | `internal/automation/cron_test.go` | occurrence UTC, missed tick skip, Redis lock 2 instance (giống `automation_test.go:136`), legacy interval không hồi quy |
| Materialize | `internal/automation/materialize_test.go` | trigger_index, upsert, disable row biến mất, `stage` XOR `worker`, snapshot id |
| Reply/merge | `.../reply_test.go`, `merge_test.go` | dedupe key, retry 5xx vs 4xx, mapping event→reply, resolve work item thứ tự ưu tiên, ambiguous, unmerged noop |
| Router | `internal/router/factory_integration_routes_test.go` | 202/200/401/404/409/413; `/webhooks/approvals` không bị shadow; GET automations/integrations; deliveries; fire |
| MCP | `internal/router/mcp_factory_tools_test.go` (F16) + contract test F19 | 5 tool visible; args/result khớp §6.6; PolicyGate allow/ask/deny; workspace; hand_back states; aegis_factory_list shape |
| Integration | `tests/integration/webhook_github_intake_test.go` (+`webhook_signature`, `webhook_idempotency`, `automation_fanout`, `merge_notification`, `factory_mcp_policy`) | ký payload → 202 → poll work item; replay → 0 thêm; 2 automation → 2 work item; merge→done; MCP policy |
| Lint/authz | `tests/authz/anonymous_blocked_test.go`, rules doc | thêm case webhook thiếu chữ ký → 401 (không nới R1); thêm R16–R19 vào `docs/architecture/load-bearing-rules.md` |

## 9. Acceptance criteria (definition of done)

- [ ] `go test -race ./internal/factory/... ./internal/automation/... ./internal/router/...` pass; `make lint` pass.
- [ ] `0020_automation_triggers.sql` up-only, một transaction, `run.sh` pass; `0015_automations.sql` sha256 không đổi (R7); legacy `automation_routes_test.go` vẫn pass.
- [ ] GitHub/Linear/Slack + custom webhook: chữ ký đúng → 202 + delivery row; sai/thiếu → 401, `signature_ok=false`, 0 work item; replay → `duplicate`, 0 work item.
- [ ] `automations/<name>/automation.md` valid (Open Factory Spec schema) → apply → rows; filter matrix khớp bảng §5.3; một event khớp 2 automation → 2 work item, 2 run; event không khớp → `ignored`.
- [ ] Cron: 2 gateway instance cùng tick → 1 lần fire; missed tick không bù; interval F13 không regress.
- [ ] Work item từ nguồn ngoài → reply/ack gửi về đúng issue/thread/comment; reply fail ghi `failed` + không chặn transition; retry được.
- [ ] `github.pull_request_merged` → resolve link → gọi F16 `OnMergeNotification` → `done` + `work_item.completed{reason:"merge_notified"}`; merged=false → không đổi state; không code nào gọi merge API.
- [ ] `POST /api/v1/factories/{id}/work-items` (F16 contract: `body`, `start_stage`, `source_ref` object, replay 200 `idempotent_replay`) + 5 MCP tool end-to-end; PolicyGate deny 403/ask 202; `hand_back` (note) → running trên cùng `wi_`.
- [ ] `GET /api/v1/factories/{id}/automations` và `/integrations` trả đúng contract; không lộ secret; delivery ledger không trả payload cho non-admin.
- [ ] R26 + R32 (DB session attribution & outbound reply redaction) có `Enforced by` trỏ test thật; `gitnexus detect_changes()` sạch; không thêm import cycle (R15).
- [ ] Outbound reply qua `internal/redact` (không lộ secret); fan-out tôn trọng `AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT` và set `application_name`/`aegis.authority_chain` trên mọi tx ghi.

## 10. Task breakdown (ước lượng)

| # | Task | File chính | Est | Phụ thuộc |
|---|---|---|---|---|
| T1 | Migration 0020 + `DeliveryStore` + `automation` struct/triggers mở rộng | `db/migrations/0020…`, `internal/factory/integration/deliveries.go`, `internal/automation/*` | 1.5d | — |
| T2 | Verifier + secret resolver + registry/adapter interface | `integration/verifier.go`, `registry.go` | 1d | T1 |
| T3 | GitHub adapter (normalize, reply, PR client cho F20) | `integration/github/*` | 2d | T2 |
| T4 | Linear + Slack adapter | `integration/linear/*`, `integration/slack/*` | 2d | T2 |
| T5 | Webhook routes + delivery worker + retry/idempotency | `router/factory_webhook_routes.go`, `cmd/gatewayd/main.go` | 1.5d | T1–T4 |
| T6 | Filter engine + automation materialize/validate + cron tick | `integration/filter.go`, `automation/cron.go`, `materialize.go` | 2d | T1 |
| T7 | Reply outbox + merge handler | `integration/reply.go`, `merge.go` | 1.5d | T1, T3–T5 |
| T8 | Factory integration routes + MCP contract test (F15/F16 sở hữu handler) | `router/factory_integration_routes.go`, contract test §6.6 | 1.5d | F16 store; T1 |
| T9 | Tests integration + authz/lint + load-bearing R26/R32 (kèm DB admission control & outbound redaction) | `tests/integration/*`, `tests/authz/*` | 2d | T1–T8 |
| | **Tổng** | | **~15 ngày người** | |

## 11. Rủi ro & câu hỏi mở

1. **D1 “100% tương thích” vs event catalogue:** schema Open Factory Spec không đóng enum event; Warp native catalogue rộng hơn §5.2 và tên alias cần provider lookup. Đề xuất v1: definition vẫn validate schema; event/key chưa hỗ trợ → lỗi validate rõ (`unsupported_event`/`deferred_resolution`) thay vì inert. Cần lead chốt ranh giới này.
2. **Multi-workspace với một path `{source}`:** cần chốt quy tắc candidate/secret (mục §5.1) hoặc thêm `?workspace_id=` bắt buộc khi mơ hồ. Nếu không, 409 là hành vi mặc định.
3. **GitHub auth:** v1 = webhook secret + token tĩnh (`AEGIS_GITHUB_TOKEN`) cho outbound; GitHub App installation (JWT/installation-token, permission per-repo) là việc riêng — chốt có cần ngay không. Outbound reply/PR cần token, không có token → `skipped`/`failed` rõ.
4. **F16/F15 contract đã chốt (2026-12-21):** F19 align §6.1/§6.6 theo F16 §7–§8 & F15 §9 (`body`, `start_stage`, `source_ref` object, DB unique idempotency, `OnMergeNotification` seam). Còn mở: capability scope names (F16 mới enforce PolicyGate + workspace) và map `target_worker`→`start_stage` (§6.1); lead chốt.
5. **PR link:** F20 đã chốt artifact `pr_link` meta `{url,repo,number,branch,head_sha}` + fallback branch `aegis/wi_<id>`/trailer — F19 dùng đúng thứ tự §7.3; vẫn cần thống nhất thực thể tạo `pr_link` (stage output hay F20 API).
6. **Retention/PII:** payload webhook chứa nội dung người dùng; default 30 ngày có hợp lý không, có cần workspace setting? Payload của delivery lỗi chữ ký có nên lưu không (hiện không lưu).
7. **Auto-disable khi mất connection / lỗi liên tiếp:** *(đã cập nhật 2026-12-23 theo Zite)* Khi lỗi do mất credential/kết nối (`org_connections` hết hạn/revoked từ F21), tạm chuyển automation sang `last_status='paused_connection'` (giữ `enabled=true` ở definition để user *Reconnect → Try again* không cần sửa git). Lỗi delivery ngẫu nhiên vẫn giữ `failed` + alert, không tự disable route.
8. **Policy/scope:** thêm rule allow cho 5 tool mới vào `deploy/aegis_permissions.yaml` (F15/F16 cũng nêu); capability scope names (`factory.read`, `work_item.*`) là đề xuất F19, chưa có trong F16 — lead chốt có enforce không. Automation writes: v1 chỉ qua definition apply (API read-only + fire/manual).

## 12. Cross-phase contract

- **F15:** snapshot `factory_definitions.files`/`summary` (F15 §4) là nguồn materialize (`automations/*/automation.md`, `webhooks/*.yaml`); F19 cần `definition.Store.Snapshot(ctx,fdefID)` + hook `Materialize(ctx, tx, factoryID, snapshotID)` sau khi lưu snapshot; validate schema F15 giữ, F19 validate semantics (`ValidateAutomation`/`ValidateWebhook`), lỗi theo field path. `aegis_factory_list` contract F15 §9.
- **F16:** `workitem.Service.Create` field §6.1 (F16 §7.1) + `source_ref` object (F19 đính kèm attribution automation); `OnMergeNotification(MergeNotification{WorkItemID,Repo,PRURL,PRNumber,MergeCommitSHA})` (F16 §7.5) cho merge; `work_item_events` + hook cho `ReplyFanout`; F16 sở hữu route `POST .../work-items` + 4 MCP tool (`mcp_factory_tools.go`); F19 sở hữu contract test xuyên suốt, không nhân đôi handler.
- **F17:** F19 chỉ lưu `target_worker`/`target_overrides`; khi fire map `target_worker` → `start_stage` (F16, §6.1) rồi F16/F17 resolve worker theo stage. `x-aegis.runnerLabels` xử lý ở F15/F17.
- **F20:** đọc `integration_deliveries` (event_kind §5.2: `pull_request_opened|review_requested|review_submitted|closed|merged|reopened`, `review.state`, `review.user`, `merged_at`, `merge_commit_sha`) hoặc hook `OnNormalizedEvent` để dựng `factory_pull_requests`/`factory_pr_events`; artifact `pr_link` là link ưu tiên; gọi GitHub client F19 (`CreatePullRequest`, `RequestReviewers`, `CreateBranch`, `CommitFile` — package `internal/factory/integration/github`) cho self-improvement `definition_pr` (repo/ref từ F15 git-backed).
- **F13:** giữ nguyên `internal/automation` interval (`Tick`, `OccurrenceID`, `DueForFire`, `fireAutomation`), `/api/v1/automations*`, `0015`; F19 chỉ thêm field + cron path; không đổi hành vi cũ.

### Phụ lục — ví dụ definition

```markdown
---
displayName: Ready Issue Intake
worker: foreman
triggers:
  - provider: github
    event: issue_labeled
    filter:
      repos: [acme-eng/storefront]
      labels:
        in: [factory-ready]
---
Pick up the labeled GitHub issue and guide it through the Factory blueprint.
Link any resulting specification or pull request back to the issue.
```

