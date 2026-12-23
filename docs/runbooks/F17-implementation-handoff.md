# Bàn giao triển khai F17 — Workers + Skills + Model Router (bản cập nhật 2026-12-22, W13–W15)

Tiếp nối F15/F16 trên `C:\AEGIS`. Nguồn sự thật: `docs/superpowers/specs/2026-12-21-aegis-f17-workers-skills-router-design.md` (448 dòng, cập nhật 22/12), `docs/superpowers/specs/2026-12-21-aegis-software-factory-spec-index.md` (R22/R30–R32), `docs/security/f17-security-review.md`. Không commit/push.

## Đã triển khai

| Phần | Kết quả | File chính |
|---|---|---|
| Migration + PG store (T1) | `0018_worker_runtime.sql` up-only 1 tx, 2 bảng `worker_snapshots` + `worker_invocations`, ULID Crockford 26 (`wsnap_`/`winv_`), CHECK state/isolation, UNIQUE `(work_item_id, worker_name)` và `run_id`, FK CASCADE/SET NULL tới F16, không ALTER migration cũ; `PostgresStore` cài đủ `worker.Store`, snapshot `ON CONFLICT DO NOTHING`, invocation giữ bất biến `run_id/engine/model/prompt_sha256` | `db/migrations/0018_worker_runtime.sql`, `internal/factory/worker/{store_pg.go,store_pg_test.go}` |
| Config / Skills / Router / Prompt (T2–T5) | Kế thừa `x-aegis` factory→workerDefaults→worker key-by-key, object/list replace; alias harness, default `claude`, role `review|verify` → `readonly`, `E0527/E0528/E0529`; skills shared+worker (worker thắng), name/64 KiB/frontmatter, ≤3 skill / 2400 token; router first-match, complexity/prompt fallback, `E0524/E0526/E0409/E_SOVEREIGN_CLOUD_ROUTE_DENIED`, `tier`; prompt 5 block, cap 12000, escape tag grounding, `E_PROMPT_TOO_LARGE` | `internal/factory/worker/{config.go,skills.go,router.go,prompt.go,config_test.go,router_test.go,prompt_test.go,testdata/prompt_golden.txt}` |
| Go + Node dispatch delta (T6/T7) | `DispatchTask` đủ 8 field F17; `POST /runs` truyền `Profile`; `NodeStatus.Labels` + `PickNodeFor` subset match least-loaded; tunnel nhận `AEGIS_RUNNER_LABELS`; engine matrix thêm `supportsModel/supportsEffort/modelArgs/effortArgs`, daemon/agent-run/deepseek truyền model/effort theo run; `env_allowlist`/`tool_policy` không đổi | `internal/queue/{scheduler.go,worker.go}`, `internal/cluster/node_registry.go`, `internal/router/{http_router.go,tunnel.go}`, `node-daemon/{daemon.mjs,agent-run.mjs,container.mjs,tunnel.mjs,coding_agent.mjs,executors/engine_matrix.mjs}`, `docs/architecture/engine-provider-matrix.md` |
| W13/W14/W15 (T11) | `isolation container\|gvisor\|microvm` → `docker`/`runsc`/`kata-runtime`, không downgrade âm thầm; `AEGIS_SANDBOX_WARM_POOL_SIZE` default 0, warm pool one-shot (claim→exec→destroy); broker mode chỉ cấp `AEGIS_BROKER_URL` + `AEGIS_WORKLOAD_TOKEN`, không API key thật; workload JWT Ed25519 (`go-jose/v3`, TTL hard cap 15m, verify `alg/iss/aud/exp/nbf/jti`); server-side floor isolation/egress + sovereign local model allowlist | `node-daemon/container.mjs`, `internal/factory/worker/{service.go,workload_token.go}`, `cmd/gatewayd/main.go` |
| API + wiring (T8/T9) | `GET /api/v1/workers` sau auth+audit, DTO allowlist (không trả instructions/secret/token), 400/404, cursor/limit/role/q; `worker.Service` nối vào `workitem.WorkerResolver` và `gateway.Config.WorkerService`, `Prepare` sinh snapshot + invocation + prompt + workload token, tự gắn `isolation:<tier>` vào `RunnerLabels` | `internal/router/worker_routes.go`, `internal/factory/worker/{types.go,contract.go,service.go}`, `internal/factory/workitem/{contract.go,dispatch.go}`, `cmd/gateway/{main.go}`, `cmd/gatewayd/main.go` |
| Rules + tests (T10) | R22/R30 vào `load-bearing-rules.md` với file test thật; engine parity, readonly fail-closed sau router, snapshot immutability, isolation/broker floor, JWT verify, container env boundary, warm pool default | `tests/integration/{worker_snapshot_matrix_test.go,worker_egress_broker_test.go}`, `docs/architecture/load-bearing-rules.md`, `docs/security/f17-security-review.md` |

## Kiểm chứng đã chạy

- `C:\Go\bin\go.exe build ./internal/... ./cmd/gateway/... ./cmd/gatewayd/... ./cmd/aegis-cli/...` → exit 0.
- `C:\Go\bin\go.exe test -count=1 ./internal/factory/... ./internal/router/... ./internal/queue/... ./internal/cluster/... ./cmd/gateway/... ./tests/integration/...` → xanh trừ 1 lỗi baseline cũ `internal/router/p2f5b_admin_endpoints_test.go:66` (`GET /admin/` 404 do thiếu `admin-console/dist`).
- `go test -count=1 -v -run 'TestR22|TestR30' ./tests/integration/...` → 5/5 PASS.
- `node tests/integration/load_bearing_rules_test.mjs` → 2/2 pass (R1–R22, R30).
- `node --test tests/integration/engine_matrix_test.mjs tests/integration/env_allowlist_test.mjs tests/integration/tool_policy_test.mjs` → 38/38 pass.
- `C:\Go\bin\go.exe vet ./internal/factory/... ./internal/router/... ./cmd/gatewayd/...` → sạch (chỉ cảnh báo unkeyed fields ở `tests/integration/auto_compound_test.go` từ trước).

## Xử lý findings từ review bảo mật F17

- **F17-F1/F5 (Cao):** `resolveContainerEnv` trong broker mode trả đúng 2 biến, không `pickEngineEnv`/`AEGIS_ENGINE_EXTRA_ENV`; workload JWT Ed25519 do gateway phát, chỉ lưu `jti` trong DB, `GET /api/v1/workers` dùng DTO allowlist; test chặn leak trong `worker_egress_broker_test.go`.
- **F17-F2 (Cao):** `applySecurityFloor` chặn hạ `isolation` / tắt `egressBroker` từ cấp dưới, sovereign có floor `gvisor`; gateway tự thêm `isolation:<tier>` vào `RunnerLabels`; daemon `--runtime=runsc|kata-runtime` không fallback; warm pool one-shot.
- **F17-F3 (Cao):** `SovereignLocalModels` (`AEGIS_SOVEREIGN_LOCAL_MODELS`) là registry tin cậy phía server; sovereign reject mọi model ngoài danh sách bất kể `tier` khai báo; resolver vẫn chặn `tier: cloud` mọi nhánh.
- **F17-F4 (Cao):** prompt composer escape `</aegis-context>` trong grounding, grounding chỉ xuất hiện 1 lần cuối; `allowed-tools` không tạo quyền (PolicyGate/R13 giữ nguyên). Còn lại: chưa có hệ thống phân tách hệ thống/dữ liệu mạnh hơn cho skill body; cần red-team riêng.
- **F17-M3 / C5:** `POST /runs` truyền `profile`; `E0529` được kiểm lại sau khi router đổi engine cuối.

## Chưa kiểm chứng / việc còn lại

1. **Postgres/NATS/Docker thật:** không có `AEGIS_TEST_PG`/`AEGIS_PG_DSN` → chưa apply `0018` trên DB sạch, chưa test trigger/FK/UNIQUE/CAS thật; chưa chạy `runsc`/`kata-runtime`, warm pool Docker thật và broker ngoài sandbox (`egress.broker.denied`, DLP, redirect/metadata block). Cần hạ tầng + integration test riêng trước production.
2. **Broker service:** repo chưa có host egress broker triển khai đầy đủ (policy/DLP/audit `egress.broker.denied`); đã có seam env + JWT issuer/verifier + fail-closed. Phải xây broker và chia sẻ `AEGIS_WORKLOAD_JWT_KEY` trước khi bật `egressBroker.enabled=true` production.
3. **Chính sách & câu hỏi mở F17:** Q1–Q10 (xem §15 design) vẫn dùng mặc định; cụ thể Q6 (không thêm MCP tool F17), Q8 (`EnsureSnapshots` eager lúc tạo work item chưa gọi từ F16), Q10 (output envelope vẫn nằm trong block [2]); chưa chốt mức floor sovereign bắt buộc `gvisor` hay `microvm` và ai được khai `tier`.
4. **`-race`:** Windows host lỗi gcc/mingw64 (`avxneconvertintrin.h`), cần CI Linux.
5. **Baseline chưa xanh:** `internal/router/p2f5b_admin_endpoints_test.go:66` (`/admin/`), `tests/unit/gateway/automation_routes_test.go:34`, `policy_wired_test.mjs` cần `grep` trên PATH.
6. **Artifact không thuộc F15–F17:** `aegis-cli.exe`, `gatewayd.exe`, `microsoft_ai_agent_platform_vi.html` (giữ nguyên).
