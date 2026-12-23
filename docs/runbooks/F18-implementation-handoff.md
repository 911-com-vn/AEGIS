# Bàn giao triển khai F18 — Scorers + Benchmarks (2026-12-22)

## Status
**Done (trong phạm vi lane F18); không commit/push, không đụng file F19/F20 hay file dùng chung.**

## Result
| Phần | Kết quả | File chính |
|---|---|---|
| Migration 0019 | Up-only, 1 transaction (R7), 5 bảng (`scorer_results`, `benchmark_suites`, `benchmark_tasks`, `benchmark_runs` B1, `benchmark_trials`) đúng prefix Crockford ULID26, CHECK `result_shape`/status/`scor:` budget, unique dedupe/current/idem, FK nội bộ CASCADE, không FK chéo F15–F17 | `db/migrations/0019_scorers_benchmarks.sql`, `internal/factory/eval/migration_test.go` |
| Validator + compile | Spec-validate F15 canonical `E05xx`/`E03xx`,mở rộng `x-aegis.evaluator` (B6) & `practiceClone` (B8) tách khỏi registry F15; target one-of, labels ≥2/pass+fail, passingScore, samplingRate, 40-hex SHA, config XOR/branch overrides; judge resolve 4 tầng + `judge_provider_route_mismatch`; budget chain + W0305 default | `internal/factory/eval/{validate.go,types.go,ids.go,sampling.go,testdata/valid/**}` |
| Đánh giá & ngân sách | In-memory + Postgres Store; FNV1a64 sampling; prompt rubric+labels+scrub qua `internal/redact`+data-untrusted delimiter; retry 429/5xx vs 401/403; deterministic evaluator 0 token; `scor:` SetLimit/TryCharge (spent+10 safety), `tsk_` nguyên vẹn; claim/idempotent dedupe; advisory-only + audit `scorer.evaluated` | `internal/factory/eval/{runner.go,judge.go,deterministic.go,store_mem.go,store_pg.go}` |
| Benchmark + B7/B8 | Sync suite/task, launch 1 tx + idempotency, `queue.Enqueue` single path + `max_parallel`, report `pass_rate`/`avg_score`/`unknown` không impute, cost sum, candidate diff `delta`+`regressions[]`, `tasks/promote` redact+pin 40-hex, practice-clone seam (default off, luôn drop) | `internal/factory/eval/{bench.go,report.go}`, `tests/integration/f18_benchmark_test.go` |
| HTTP routes | 5 route §6.1–6.5 + 3 optional §6.6 sau `auth.RequireBearerHandler`+audit+workspace 404, DTO allowlist không lộ secret/budget key; không thêm MCP tool | `internal/router/factory_eval_routes.go`, `internal/router/factory_eval_routes_test.go` |
| R23/R24/R25 | 3 file integration thật chạy được không cần PG/NATS; lead đã trỏ rules vào đây | `tests/integration/f18_{scorer_pipeline,scorer_budget,benchmark}_test.go`, `docs/architecture/load-bearing-rules.md:46-48` |

## Evidence (lệnh + kết quả thực chạy)
1. `& 'C:\Go\bin\go.exe' build ./internal/factory/eval/... ./internal/router/... ./cmd/gateway/...` → **PASS** (exit 0).
2. `& 'C:\Go\bin\go.exe' test -count=1 ./internal/factory/eval/... ./tests/integration/...` → **PASS** (`eval` ok 0.57s, `integration` ok 1.20s; gồm 10 test `TestF18*`).
3. `node tests/integration/load_bearing_rules_test.mjs` → **PASS** (2/2; R23–R25 có `Enforced by` trỏ đúng 3 file F18).
4. `& 'C:\Go\bin\go.exe' test -count=1 ./internal/router/...` → **FAIL 1 lỗi baseline cũ**: `internal/router/p2f5b_admin_endpoints_test.go:66 GET /admin/: got 404 want 200` (thiếu `admin-console/dist`, có từ trước F18); `TestF18RoutesCanonicalFiveAndOptional` PASS.
5. `internal/factory/eval/migration_test.go:26` static assertion 0019 PASS; `:66` `TestMigration0019Postgres` tự skip khi không có `AEGIS_TEST_PG`/`AEGIS_PG_DSN`.

## Defer / chưa kiểm chứng
- **Wiring gatewayd/NATS/Asynq thật:** `RegisterEvalRoutes`, `eval:tick`, `scorer:judge` worker và `benchmark:launch` cung cấp seam (`EvalDeps`/`eval.Config`/`JobEnqueuer`), nhưng chưa gắn vào `cmd/gatewayd/main.go` và `cmd/gateway/nats_consumer.go` (file dùng chung, ngoài phạm vi lane) → chưa chạy end-to-end với Redis/Postgres/NATS thật.
- **Postgres thật:** `PostgresStore` biên dịch đủ `eval.Store` nhưng chưa apply 0019 trên DB sạch do không có `AEGIS_TEST_PG`/`AEGIS_PG_DSN`; cần chạy `db/migrations/run.sh` + `TestMigration0019Postgres` trước production.
- **Judge provider thật / 6 template mặc định (§4.3), eval:tick backstop đầy đủ (quét `stage_runs` terminal), practice-clone DB thật** để defer sang wiring/ops.
- `-race` trên Windows host gặp lỗi toolchain gcc/mingw64 từ trước; cần CI Linux.

## Câu hỏi mở (đã nêu trong spec §11, chưa tự quyết thay lead)
1. Gateway judge route/credential env cụ thể (`AEGIS_EVAL_JUDGE_ROUTES`, default provider) và có bật ZDR/internal provider không?
2. Có chấp nhận judge là gateway LLM call không sandbox cho v1, và `scorer.runner/secrets/mcpServers` chỉ validate không thực thi?
3. Transcript nguồn: chấp nhận `stage_runs.output_text` (64 KiB tail) + `output_json` hay cần bảng transcript đầy đủ 60k token?
4. Benchmark worker-target → `start_stage` đầu tiên theo document order (L18) cần lead chốt với F16; benchmark vượt ngưỡng tiền có cần approval broker không (hiện dùng task budget theo L15)?
