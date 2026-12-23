# F17–F20 Spec Delta Queue — Handoff (commit 6297f70, 2026-12-23)

Phạm vi: `F17-Δ1`, `F17-Δ2 (W16)`, `F19-Δ1 (D19.11)`, `F19-Δ2 (D19.12)`, `F20-Δ1 (F20-D11)` + artifact `/purge`. Tuân thủ R7: **không** sửa `0005`–`0021`; mọi DDL bổ sung nằm trong `db/migrations/0022_f17_f20_zite_deltas.sql` (up-only, 1 transaction, additive `CREATE TABLE IF NOT EXISTS` / `ADD COLUMN IF NOT EXISTS`, không DROP / không ALTER cột cũ). Không đụng `cmd/gateway*`, `docs/architecture/load-bearing-rules.md`, progress spec, hay lane F21.

## 1. Migration `0022_f17_f20_zite_deltas.sql`
- `broker_call_traces` (id, workspace_id, run_id, stage_run_id, target_host, method, status_code, duration_ms, blocked, created_at) — **không** có cột secret/body/URL/header.
- `spend_pools` (shared_limit_usd, default_limit_usd, period `month|week`) + `principal_spend_limits` (mode `use_default|unlimited|custom_limit`, limit_usd ≥ 0).
- `automations`: `skip_reason`, `is_test`, `paused_connection`; `integration_deliveries`: `skip_reason`, `is_test`; `work_item_events`: `resume_from_stage`; `artifacts`: `purged_at`.
- Lưu ý: DB `aegis_test` có sẵn nhưng lane này **không apply migration trực tiếp**; cần chạy `db/migrations/run.sh` trước khi test Postgres-backed store.

## 2. F17-Δ1 — Broker call trace
- `internal/factory/worker/broker_trace.go`: `BrokerCallTrace`, `BrokerTraceStore` (`RecordBrokerCall`, `ListByRun`), `RunWorkspaceLookup`, `MemoryBrokerTraceStore`, `PostgresBrokerTraceStore`, `NewPostgresBrokerTraceStoreFromEnv`.
- `SanitizeBrokerTarget` tách `host[:port]`, xóa userinfo/scheme/path/query; `Method` chỉ cho phép ký tự verb an toàn (cả `TOOLS/CALL` cho MCP).
- Route `GET /api/v1/runs/:id/broker-traces` đăng ký trong `internal/router/factory_eval_routes.go` qua `EvalDeps.BrokerTraces` (tự tạo store từ `AEGIS_PG_DSN` nếu để nil); bearer + audit middleware, scope workspace → cross-workspace 404, ghi audit `broker.traces.listed`.

## 3. F17-Δ2 — Semantic Model Tiers (W16)
- `internal/factory/worker/model_tiers.go`: `AEGIS_MODEL_TIERS` JSON `{slug: {engine?, model, tierKind:"local"|"cloud"}}`, fail-closed `E0524_ROUTER_TARGET` cho tier lạ/JSON hỏng, `E_SOVEREIGN_CLOUD_ROUTE_DENIED` cho `tierKind=cloud` trên workspace sovereign.
- Precedence: rule engine > tier.engine > router.engine > worker/base engine; `AEGIS_MODEL_TIERS` là nguồn authority cho model concrete (đổi env đổi model mà không sửa `worker.md`).
- `router.go` chấp nhận `tier:<slug>` làm target concrete; `service.go` resolve cả router target lẫn worker core `model: tier:<slug>`, ghi `tier_slug`/`tier_kind`/`tier` vào `RouterDecision.Resolved` và `WorkerInvocation.RouterDecision`.
- Unit test precedence: `internal/factory/worker/model_tiers_test.go`; integration: `tests/integration/f17_f20_delta_model_tiers_test.go`.

## 4. F19-Δ1 / D19.11 & F19-Δ2 / D19.12
- `internal/factory/integration/automation_dx.go`: `FireOptions` (`mode=live|test`, `use_last_delivery`, `sample_payload`, `skip_waits`, `resume_from_stage`), `ExecuteManualFire`, `ClassifySkipReason`, `IsBotSender`, `ConnectionChecker`, `IsTestDelivery`/`IsTestSourceRef`. `mode=test` gắn `is_test=true` trên delivery + `source_ref`, audit `automation.fire.test`; `resume_from_stage` đặt `start_stage` & `reused=true`.
- `fanout.go`/`deliveries.go`/`filter.go`: ghi `skip_reason` (`bot_filtered`, `label_mismatch`, `connection_missing`); `LastDeliveryLookup` cho `use_last_delivery`; hỗ trợ trigger `db_change` (`record_inserted|updated|deleted`, map sang F16 source `automation`, giữ `source_ref.provider=db_change`).
- `internal/automation/automation_dx.go`, `cron_dx.go`, `cron.go`: `MaterializeUnpublished` + `PublishAutomation` + `PauseConnection` (giữ `enabled=true`, `last_status='paused_connection'`), `ConnectionChecker`, cron `schedule.timezone` optional (default UTC).
- `internal/factory/integration/pgsource/pg_automation_source.go`: đọc 3 cột mới, bỏ qua `paused_connection` khi list cron/event, implement `UnpublishedMaterializeStore`. Vì CHECK `trigger_kind` trong `0020` (R7) chỉ có `interval|cron|event|webhook`, `db_change` lưu DB với `trigger_kind='event'` + `trigger_spec.trigger_kind='db_change'` (router đọc `trigger_spec` trước).
- Route bổ sung trong `factory_integration_routes.go`: `POST /api/v1/factories/:id/automations/:automation_id/publish` (admin-only, audit `automation.published`); `/fire` trả thêm `mode`, `is_test`, `reused_stages`, `used_last_delivery`, `skip_reason`.

## 5. F20-Δ1 — Spend ceiling + artifact purge
- Package mới `internal/factory/spendlimit`: `Policy`/`Override`, `MemoryStore`/`PostgresStore`, `Checker.Check`/`Charge` đọc `task_budget` (0012) theo khóa rolling `month|week`, shared pool + default + override. `limit=0` khóa ngay chi tiêu AI mới, không ảnh hưởng endpoint đọc. Không reserve quota chết.
- `GET/PUT /api/v1/workspaces/{id}/spend-limits` trong `factory_f20.go` (admin-only, scope workspace, audit `spend_limit.updated`; `F20Deps.SpendLimits` tự init từ `AEGIS_PG_DSN` khi nil).
- `internal/factory/artifact/**`: `BlobStore.Delete`, `ArtifactStore.Purge`, `Artifact.PurgedAt`/`ErrPurged`, `Service.Purge` (admin-only, xóa blob thật + set `purged_at` + audit `artifact.purged`). `POST /api/v1/artifacts/{id}/purge` trả 410 `artifact.purged` cho `/content` và `/get` sau purge.

## 6. Kiểm chứng (chạy thật, 2026-12-23)
| Lệnh | Kết quả |
|---|---|
| `& 'C:\Go\bin\go.exe' build ./internal/... ./cmd/gateway/...` | **PASS** (exit 0) |
| `& 'C:\Go\bin\go.exe' test -count=1 ./internal/factory/... ./internal/automation/... ./tests/integration/... ./tests/authz/...` | **PASS** (tất cả package OK, kể cả 3 file test `f17f20delta*`) |
| `node tests/integration/load_bearing_rules_test.mjs` | **FAIL (ngoài lane)**: `ENOENT ... C:\AEGIS\build` do dòng R35 trong `docs/architecture/load-bearing-rules.md` có `chat\|plan\|build\|auto` không escape `|`, nên parser của gate hiểu `build` là artifact path. File này thuộc file dùng chung bị cấm sửa trong lane này; cần lane sở hữu R35 sửa thành `chat/plan/build/auto` hoặc escape `\|`. |

## 7. Điểm chưa chắc / follow-up
1. **Gateway wiring production**: do không được đụng `cmd/gateway*`, các store mới (`broker_call_traces`, `spendlimit`) tự khởi tạo từ `AEGIS_PG_DSN` trong `RegisterEvalRoutes`/`RegisterF20Routes` khi deps field nil; chưa có unit test chạy thật trên Postgres `aegis_test` (migration 0022 chưa apply). Cần lane wiring xác nhận pool/DSN production.
2. **Metrics prod loại trừ test run**: `is_test=true` đã được gắn trên delivery và `work_items.source_ref`; `internal/factory/metrics/postgres_source.go` nằm ngoài lane này nên truy vấn metrics chưa thêm `WHERE is_test = FALSE` — cần follow-up để hoàn tất D19.11(a) ở tầng aggregate.
3. **Blob content-addressed dùng chung**: `/purge` xóa blob theo `storage_key` (SHA256); nếu 2 artifact cùng nội dung chia sẻ 1 blob, xóa của một artifact sẽ làm blob của artifact kia mất theo đúng yêu cầu hard-delete. Cân nhắc ref-count nếu cần giữ artifact còn hiệu lực.
4. `db_change` không thêm giá trị vào CHECK `automations.trigger_kind` (R7); lưu dưới `event` + `trigger_spec.trigger_kind`.
