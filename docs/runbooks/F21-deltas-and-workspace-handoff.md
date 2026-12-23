# Bàn giao Spec Delta Queue (F17–F20) + F21 (2026-12-23)

Bám commit `6297f70` (`Spec-Rev 2026-12-23.2`) và giao thức `AGENTS.md`. Không commit/push; không sửa migration đã ship `0005`–`0021` (R7). Chi tiết lane: `docs/runbooks/F17-F20-deltas-handoff.md`, `F21-core-handoff.md`, `F21-routes-handoff.md`.

## Đã triển khai

| Đợt | Migration | Nội dung | Luật |
|---|---|---|---|
| F17-Δ1 | `0022_f17_f20_zite_deltas.sql` (`broker_call_traces`) | `worker/broker_trace.go` ghi trace nhẹ `{run_id, stage_run_id, target_host, method, status_code, duration_ms, blocked}` (không secret/body); `GET /api/v1/runs/:id/broker-traces` sau auth+audit | — |
| F17-Δ2 | env/code (`AEGIS_MODEL_TIERS`) | `worker/model_tiers.go`: `model: tier:<slug>` → concrete `{engine?, model, tierKind}`, chặn `tier:cloud` trên sovereign, tier lạ `E0524` | — |
| F19-Δ1 | `0022` (`skip_reason`, `is_test`, `paused_connection`, cron timezone, `db_change`) | `automation/automation_dx.go`, `integration/automation_dx.go`, `/fire` `mode=test`/`use_last_delivery`/`sample_payload`/`skip_waits`/`resume_from_stage`, `/publish`, cron TZ | R36 |
| F19-Δ2 | `0022` | `MaterializeUnpublished`: automation từ import/clone mặc định `enabled=false`, `last_status='unpublished'` | R36 |
| F20-Δ1 | `0022` (`principal_spend_limits`, `spend_pools`, `purged_at`) | package `spendlimit` (rolling month/week, `limit=0` khóa ngay), `GET/PUT /api/v1/workspaces/:id/spend-limits`, `POST /api/v1/artifacts/:id/purge` (xóa blob + 410 + audit) | R36 |
| F21 | `0023_workspace_apps_workflows.sql` (10 bảng, 1 tx) | `internal/workspace/{connections,data,backups,security,webhooks,preview,agentmode,routeadapter}`: 3-tier integration, Dynamic DB (formula/lookup/rollup/user/auto_id/ai_autofill `tier:mini` + `auto_run=false` + `test-sample` ≤5, CSV ≤10k, `ws_change_outbox`), Named/Safety Backups + Restore preview + Safe Clone, Security Scan readonly + Fix/Ignore/Reopen, Outbound Webhooks HMAC+SSRF, Preview Proxy F20.1, 4 Agent Modes | R33–R35 |
| Routes/MCP/Console | — | `internal/router/{workspace_f21_routes,mcp_workspace_f21}.go` (toàn bộ §6 + 3 MCP tool qua PolicyGate R13 + `/preview/:art_id/*`), `admin-console/src/screens/WorkspaceApps.tsx`, `deploy/aegis_permissions.yaml` (allow 3 tool F21) | R33–R35 |

**Wiring production:** `cmd/gateway/main.go` (`Config.F21Deps` → routes + MCP), `cmd/gatewayd/factory_wiring.go` + `main.go` (`routeadapter.New(pool)` + `AttachSecurity` với `workitem.Service` + audit ledger). Delta routes tự lấy `AEGIS_PG_DSN` tại registration.

## Kiểm chứng đã chạy

- `0022` + `0023` đã apply trên **cả `aegis` và `aegis_test`** với ledger checksum; `aegis` có 20 migration `0005`–`0023`.
- `& 'C:\Go\bin\go.exe' build ./internal/... ./cmd/gateway/... ./cmd/gatewayd/... ./cmd/aegis-cli/...` → exit 0.
- `go test -count=1 ./...` với `AEGIS_PG_DSN`/`AEGIS_TEST_PG` → **toàn bộ package PASS** (Postgres thật, gồm 8 test `TestF21*` integration, 3 test `f17f20delta*`, F13 interval, F19 admission).
- `node tests/integration/load_bearing_rules_test.mjs` → 2/2 (R1–R36); `policy_wired_test.mjs` → 2/2; `tests/qa/f18_f20_contract_gate.mjs` → **181 PASS / 0 FAIL / 0 WARN**.
- `pnpm --dir admin-console build:embed` → SPA thật vào `internal/console/dist` (thay placeholder), `pnpm --dir admin-console test` → 19/19, `tsc --noEmit` → 0 lỗi, `go build ./internal/console/... ./cmd/gateway/...` → exit 0.
- Sửa 2 lỗi tích hợp thật: `TestFireOnceHonoursEnabledAndOccurrence` flake ở biên 1h (anchor vào giữa bucket), `TestF19PostgresAdmissionAndDeliveryIdempotency` cần `0012`+`0013`+`0021`+`0022` trong schema disposable.

## Đợt dọn tồn đọng (2026-12-23, lượt tiếp theo)

- `internal/factory/metrics/postgres_source.go`: loại `integration_deliveries.is_test = TRUE` khỏi repo coverage và `work_items.source_ref.is_test = TRUE` khỏi task IDs, stage_runs, scorer_results → test-run `mode="test"` (F19-Δ1) không vào metrics production; chứng minh bằng `tests/integration/f20_metrics_test_run_exclusion_test.go` trên Postgres thật.
- Đồng bộ `docs/superpowers/specs/2026-12-21-aegis-f18-scorers-benchmarks-design.md` §4.1 với contract code: `x-aegis.evaluator = {mode, rules[]}` (chấm dứt lệch scalar).
- Bổ sung 3 test-plan artifact còn thiếu: `tests/integration/f18_routes_test.go`, `f18_migration_test.go`, `f19_webhook_github_intake_test.go`; gate R28 chuyển thành kiểm chứng tự động (`cost_tenths` chỉ đọc vào DTO, không vào `compute.go`).

## Còn mở

- Hạ tầng thật: Redis/NATS/Asynq, Docker/runsc/Kata, judge provider, upstream tunnel cho preview proxy; `-race` trên CI Linux.
- 3 câu hỏi F21 §10: `ws_records` JSONB vs PG schema riêng; CSV vs Google Sheets v1; preview `public` có bật v1 không (hiện vẫn yêu cầu bearer).
- 15 finding bảo mật Cao F18–F20 đã được vá và đã đối chiếu/kiểm chứng trên code chốt (commit `8b563b9`, đã push `origin/main`; `go test ./...`, `go test -race ./...`, QA 181 PASS/0 FAIL/0 WARN). Còn hạ tầng thực tế chưa kiểm chứng: PG cluster riêng cho practice clone, GitHub App installation token.
