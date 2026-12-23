# Bàn giao tích hợp F18–F20 (2026-12-22)

Hoàn tất triển khai F18 (Scorers + Benchmarks), F19 (Integrations + Automations), F20 (Self-improvement + Metrics + Artifacts) trên `C:\AEGIS`, bám bản spec cập nhật `c5741c6` (B6–B8, D19.9/D19.10, F20-D9/D10, R23–R32). Không commit/push. Chi tiết từng lane: `docs/runbooks/F18-implementation-handoff.md`, `F19-implementation-handoff.md`, `F20-implementation-handoff.md`.

## Tổng hợp đã triển khai

| Phase | Migration | Package / route chính | Luật tải trọng |
|---|---|---|---|
| F18 | `0019_scorers_benchmarks.sql` (5 bảng, 1 tx) | `internal/factory/eval/**` (validator, sampling FNV1a64, judge + deterministic B6 0 token, `scor:` budget, report + candidate diff B8, promote B7, practice-clone seam); `internal/router/factory_eval_routes.go` (5+3 route) | R23–R25 |
| F19 | `0020_automation_triggers.sql` (ALTER `automations` + 2 bảng, 1 tx, giữ `0015`) | `internal/factory/integration/**` (HMAC constant-time fail-closed, adapter GitHub/Linear/Slack, filter AND, delivery ledger, reply outbox + `internal/redact` + attribution, merge `merged=true` chỉ gọi F16, admission + `SET LOCAL`); `internal/automation/{cron,materialize}.go`; `internal/router/factory_webhook_routes.go`, `factory_integration_routes.go`; `integration/pgsource` | R26, R32 |
| F20 | `0021_self_improvement.sql` (6 bảng + view + `BEGIN/COMMIT`, 1 tx) | `internal/factory/{selfimprove,metrics,artifact}/**` (tick/claim/release, 1 `queue.Enqueue`, `## Regressions addressed`, regression gate D9 fail-closed, D10 5 harness components, metrics 6 nhóm single-source `task_budget`, Postgres `Source`, artifacts 50 MiB/MIME sniff/redact/revoke 410); `internal/router/factory_f20.go`, `mcp_factory_f20.go` | R27–R29, R31 |

## Wiring production (lead)

- `cmd/gateway/main.go`: `Config.{EvalDeps, IntegrationWebhookDeps, IntegrationDeps, F20Deps}` → register F18/F19/F20 routes (webhook route đăng ký sau `RegisterRoutes` để không shadow F5 `/webhooks/approvals`) + 2 MCP tool F20 trước PolicyGate R13.
- `cmd/gatewayd/factory_wiring.go` + `cmd/gatewayd/main.go`: khi có `AEGIS_PG_DSN`, dựng Postgres store cho cả 3 pha, adapter async `integration:deliver`/eval job, `automation.CronTick` mỗi phút, `f20ConfigResolver` đọc `x-aegis.selfImprovement` + scorer opt-in; `deploy/aegis_permissions.yaml` thêm `allow` cho `aegis_factory_metrics`/`aegis_improvement_list`.
- `internal/router/approval.go`: `F20ApprovalGuard` trước `AuthorizeDecision` và `F20ApprovalDecisionHook` sau `store.Update` cho `Action=factory.improvement` (cả nhánh F4 và F5).
- `node-daemon/daemon.mjs` + `executors/self_improve.mjs`: route `context.kind='self_improvement'` (prompt render từ failure data đã escape, không apply/merge), bridge `AEGIS_PRACTICE_DB_URL` cho trial (tắt trong broker mode W14).
- `admin-console/src/screens/{FactoryMetrics,FactoryImprovements}.tsx`, `api/{metrics,improvements}.ts`, route trong `App.tsx`, 2 file vitest.
- Sửa lỗi QA gate `tests/qa/f18_f20_contract_gate.mjs`: hàm `wired()` dùng `forEach` nên luôn trả `null` dù đã có call site; đổi sang vòng `for` trả đúng vị trí.

## Kiểm chứng đã chạy

- `C:\Go\bin\go.exe build ./internal/... ./cmd/gateway/... ./cmd/gatewayd/... ./cmd/aegis-cli/...` → exit 0.
- `go test -count=1 ./...` với `AEGIS_PG_DSN`/`AEGIS_TEST_PG` trỏ DB thử nghiệm `aegis_test` → **toàn bộ package xanh** (bao gồm test Postgres thật của F15–F20: `TestPostgresStoreIntegration`, `TestPostgresWorkItemStoreIntegration`, `TestPostgresWorkerStoreIntegration`, `TestMigration0019Postgres`, `TestF19PostgresAdmissionAndDeliveryIdempotency`, `TestPostgresTaskBudgetConcurrentCharges`, audit immutable).
- DB `aegis` (do người dùng tạo): 18 migration `0005`–`0021` đã apply, checksum khớp 18/18 (R7); schema copy sang `aegis_test` để test không làm bẩn DB chính.
- Đã sửa 3 lỗi baseline: `tests/unit/gateway/automation_routes_test.go:34` (thiếu đối số locker), `internal/console/dist/index.html` placeholder cho `GET /admin/`, `tests/integration/policy_wired_test.mjs` (thay `grep` bằng Node FS walk), và lỗi cô lập schema của `TestF19PostgresAdmissionAndDeliveryIdempotency` (`RuntimeParams["search_path"]`).
- `node tests/integration/load_bearing_rules_test.mjs` → 2/2 PASS (R1–R32); `node tests/integration/policy_wired_test.mjs` → 2/2 PASS.
- `node tests/qa/f18_f20_contract_gate.mjs` → **179 PASS / 0 FAIL / 5 WARN**.
- `node --test tests/integration/{engine_matrix,env_allowlist,tool_policy}_test.mjs` → 38/38 PASS; `node --check node-daemon/daemon.mjs` + `executors/self_improve.mjs` → sạch.

## Quyết định chốt / điểm còn mở

- **Shape `x-aegis.evaluator`:** chốt object `{mode: llm|deterministic, rules[]}` (đồng bộ F15 `xaegis.go` + F18 validator + 16 subtest), thay vì scalar `evaluator: deterministic` + `rules[]` ngang cấp như F18 §4.1; cần cập nhật văn bản spec nếu muốn nhất trí 100%.
- **Chưa kiểm chứng môi trường thật:** Postgres đã xong (xem trên), nhưng chưa có Redis/NATS/Asynq/Docker/runsc/Kata/judge provider thật; `-race` lỗi toolchain gcc/mingw64 trên Windows (cần CI Linux).
- **Vitest console chưa chạy được:** `admin-console/node_modules` chưa cài (`vitest` không resolve); 2 file test đã viết nhưng chưa verify runtime; `internal/console/dist/index.html` mới là placeholder, cần `pnpm --dir admin-console build:embed` để nhúng SPA thật.
- **Còn lại theo spec:** judge route/credential production (`AEGIS_EVAL_JUDGE_ROUTES`), GitHub/Linear/Slack token outbound + custom webhook config từ definition, workspace member directory cho reviewer pool `custom`, S3/MinIO BlobStore, preview URL serving (F20.1), và 6 scorer template mặc định. Các seam fail-closed đã có; không mở đường self-apply/self-merge.
