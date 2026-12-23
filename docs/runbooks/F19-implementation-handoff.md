# F19 — Implementation Handoff (Integrations + Event Automations)

> Ngày: 2026-12-22 · Phạm vi: lane F19 theo spec `docs/superpowers/specs/2026-12-21-aegis-f19-integrations-automations-design.md` (§§2–7, §9, D19.1–D19.10), anchor R26/R32.
> Không commit/push; không đụng file F18/F20 hay file dùng chung (`cmd/gateway*`, `docs/architecture/load-bearing-rules.md`, progress doc).

## 1. Artifacts

| Phần | File |
|---|---|
| Migration up-only 1 tx (R7, không sửa 0015) | `db/migrations/0020_automation_triggers.sql` |
| Verifier HMAC-SHA256 constant-time + secret resolver fail-closed | `internal/factory/integration/verifier.go` |
| Adapter interface + registry (github/linear/slack/custom; planned → `not_implemented`) | `internal/factory/integration/registry.go`, `github_adapter.go`, `linear_adapter.go`, `slack_adapter.go`, `custom_adapter.go` |
| Outbound GitHub REST client (F20 PR client, không merge API) | `internal/factory/integration/github/client.go` |
| Filter engine + canonical event catalogue | `internal/factory/integration/filter.go` |
| Delivery ledger (memory + Postgres, insert-idempotent) | `internal/factory/integration/deliveries.go` |
| Reply outbox + dispatcher + `workitem.ReplySink` (D19.9) | `internal/factory/integration/reply.go` |
| Merge notification resolver (priority + `merged=true` only) | `internal/factory/integration/merge.go` |
| Fan-out processor + admission control + SET LOCAL tx attribution (D19.10) | `internal/factory/integration/fanout.go`, `admission.go` |
| CronTick UTC + materialize OFS `automation.md` | `internal/automation/cron.go`, `materialize.go` (+ tests) |
| Ingress + Factory endpoints | `internal/router/factory_webhook_routes.go`, `factory_integration_routes.go` |
| R26/R32 gates | `tests/integration/f19_*_test.go` (6 file) |

## 2. Hành vi chính đã cài

- **Ingress:** `POST /api/v1/webhooks/{source}` ngoài bearer group; raw body ≤ 1 MiB; verify trước parse; 401 `missing_signature`/`bad_signature` + rejected delivery (`payload=NULL`), 202 accepted, 200 `duplicate`, 503 `secret_unconfigured` (không dev default), 404 `unknown_source`, 413 `payload_too_large`, 429 `rate_limited`. F5 `/webhooks/approvals` được guard không bị shadow.
- **Secret:** `AEGIS_INTEGRATION_SECRETS_FILE` (`workspaces.<ws>.<name>`, hỗ trợ `env:VAR`, reload mtime/30s) → env built-in GitHub/Linear/Slack → `AEGIS_SECRET_<secretName>` custom.
- **Fan-out:** một event khớp **mọi** automation enabled (AND filter, any-value, empty wildcard, `in`∩`not_in` → `conflicting_matcher`, `skip_bots` mặc định `all`, `labels` trên `issue_labeled`, nested `payload`, unknown key reject); mỗi match = 1 work item với `idempotency_key = delivery:<row>:<automation_id>` + attribution `source_ref`.
- **Merge:** chỉ `github.pull_request_merged` (`merged=true`) gọi `workitem.Service.OnMergeNotification`; `merged=false` no-op; priority `pr_link` artifact > branch `aegis/wi_<id>` > trailer `AEGIS-Work-Item` > `source_ref`. Không có code gọi merge API.
- **Reply & DB (R32):** mọi outbound body qua `internal/redact`, gắn `X-AEGIS-Work-Item` + `X-AEGIS-Authority-Chain-Hash`; outbox `dedupe_key`; fan-out semaphore `AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT` (default 20), `statement_timeout` `AEGIS_INTEGRATION_DB_TIMEOUT_MS` (default 5000), mọi tx ghi `SET LOCAL application_name='aegis:f19:<source>:<id>'` + `SET LOCAL aegis.authority_chain=...`.
- **Cron/materialize:** `CronTick` UTC dùng `robfig/cron/v3`, occurrence lock cùng namespace F13 + DB CAS, tick trễ bỏ qua; materialize theo `(factory_id,name,trigger_index)`, disable row biến mất, `stage` XOR `worker`; F13 interval giữ nguyên.

## 3. Kiểm chứng

- `go build ./internal/factory/integration/... ./internal/automation/... ./internal/router/... ./cmd/gateway/...`
- `go test -count=1 ./internal/factory/integration/... ./internal/automation/... ./tests/integration/...`
- `node tests/integration/load_bearing_rules_test.mjs`: R26/R32 artifacts đủ; gate hiện fail ở R23/R24/R25 do 3 file test F18 chưa tồn tại (lane F18).
- `go test -race` trên Windows hiện lỗi toolchain mingw (`__m128bh` trong `runtime/cgo`), không phải lỗi F19; cần chạy race trên CI Linux.
- PG thật (khi có `AEGIS_TEST_PG`/`AEGIS_PG_DSN`): `TestF19PostgresAdmissionAndDeliveryIdempotency` apply 0015/0016/0017/0020 vào schema tạm, kiểm tra SET LOCAL readback + unique `(source, delivery_id)`; tự skip khi không có DSN.

## 4. Defer / điểm chưa chắc

1. **Wiring `cmd/gateway*`, asynq handlers, cron ticker** thuộc file dùng chung bị loại khỏi lane → route/worker chưa tự mount trên gateway binary; cần lead/owner gateway wire `RegisterFactoryWebhookRoutes` (sau `RegisterRoutes`), `RegisterFactoryIntegrationRoutes`, worker `integration:deliver`/`integration:reply`, `automation.CronTick`.
2. **Postgres/NATS thật không có tại máy này** (`AEGIS_TEST_PG`/`AEGIS_PG_DSN` unset): test PG tự skip; chỉ kiểm chứng static + in-memory + cú pháp SQL. Cần chạy `db/migrations/run.sh` trên DB sạch trước production.
3. **Workspace resolution đa workspace** (§5.1 candidate ambiguity 409) chưa nối với registry factory thực; hiện `workspace_id` query chỉ dùng để resolve secret. Cần lead chốt multi-workspace candidate map.
4. **Alias resolution (`deferred_resolution`)**, F15/F16 MCP policy contract test, OAuth/App installation, GitLab/Teams/Jira/Azure DevOps adapters: nằm ngoài v1/defer theo spec §1.2, §11.
5. **Baseline / lane song song:** lỗi biên dịch từ file của lane khác (nếu còn) không thuộc F19; báo rõ khi kiểm chứng.
