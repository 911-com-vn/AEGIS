# Bàn giao triển khai F16 — Work Item + Blueprint Runtime + Foreman + Gates (2026-12-22)

Tiếp nối F15 trên `C:\AEGIS`. Nguồn sự thật: `docs/superpowers/specs/2026-12-21-aegis-f16-work-item-blueprint-design.md` (§§1–17). Không commit/push. Q1–Q9 dùng mặc định thiết kế (chờ member chốt).

## Đã triển khai

| Phần | Kết quả | File chính |
|---|---|---|
| Hợp đồng chung | Kiểu dữ liệu + `Store`, `DefinitionReader`, `ApprovalCreator`, `WorkerResolver`, `ReplySink`, `Service` API | `internal/factory/workitem/{types,contract}.go`, `internal/factory/blueprint/types.go` |
| Migration + PG store (T1) | `0017_work_items.sql` up-only 1 tx, 6 bảng + index/CHECK/UNIQUE theo §4, ULID Crockford 26, không FK cứng F15; `PostgresStore` cài đủ `Store` (idempotent, Lock, Save, Claim*, seq, OpenGates, TickCandidates SKIP LOCKED) | `db/migrations/0017_work_items.sql`, `internal/factory/workitem/store_pg.go`, `store_pg_test.go` |
| Blueprint compiler + envelope + evidence (T2/T3) | `Compile(snap)` giữ thứ tự gate từ YAML, resolve `{file:}`, nested scope + ScopePath, gate target sibling/end, blueprint-less synthesize `respond`; `aegis-output`/`aegis-decision` fenced parser + `ValidateDecision`; `InputsSHA256`/`EvidenceWith` | `internal/factory/blueprint/{compile,envelope,evidence,compile_test,envelope_test}.go`, `testdata/**` |
| Service lõi (T4/T5/T6) | State machine §3, create pin snapshot + budget `tsk_`, deterministic fast-path + foreman turn qua `queue.Enqueue` (không path thứ hai), gates ↔ F5 approval broker (`factory.gate`, `wi:`+, RunID rỗng, TTL 86400, expired→reissue), `decision_evidence` cho entry/gate/transition, followup / hand-back / cancel / merge notification / tick | `internal/factory/workitem/{service_impl,dispatch,driver,lifecycle}.go`, `internal/factory/foreman` (gộp trong `dispatch.go`/`driver.go`) |
| API + MCP (T7/T8) | 7 route `/api/v1/factories/:id/work-items...`, `/api/v1/work-items/:id...` sau auth+audit, workspace 404, 401/400/404/409/422; 4 MCP tool (`create/get/followup/hand_back`) qua PolicyGate + principal từ context; rule policy mẫu | `internal/router/{work_item_routes,mcp_factory_tools}.go`, `deploy/aegis_permissions.yaml` |
| Wiring (T7/T9) | `gateway.Config.WorkItemService` → routes + MCP; `gatewayd` khởi tạo pool + `PostgresStore` + `Service` khi có `AEGIS_PG_DSN`, tick 10s, `gateHookedApprovalStore` gọi `OnGateApproval` sau persist, NATS tap stdout 256 KiB chỉ bật khi bus `tls://` + credentials | `cmd/gateway/main.go`, `cmd/gatewayd/main.go`, `cmd/gateway/nats_consumer.go`, `docs/runbooks/f16-wiring-notes.md` |
| Tests + rules (T10) | 26 hàm test (36 subtest) service/router/MCP/integration + F16-L1–L3; R19–R21 nối vào load-bearing rules; rà soát bảo mật F16-F1..F5 | `internal/factory/workitem/service_test.go`, `internal/router/work_item_routes_test.go`, `tests/integration/work_item_{flow,dispatch_single_path,gate}_test.go`, `docs/architecture/load-bearing-rules.md`, `docs/security/f16-security-review.md` |

## Kiểm chứng đã chạy

- `C:\Go\bin\go.exe build ./internal/factory/... ./internal/router/... ./cmd/gateway/... ./cmd/gatewayd/... ./cmd/aegis-cli/...` → exit 0.
- `go test -count=1 ./internal/factory/... ./cmd/gateway/... ./tests/integration/...` → xanh (`blueprint`, `definition`, `workitem`, `cmd/gateway`, `tests/integration`).
- `go test -count=1 -run 'Factory|WorkItem|MCP|Policy|Auth' ./internal/router/...` → xanh.
- QA second-gate regression `TestWorkItemFlowSecondGateOpensAfterDecision` → PASS sau khi giữ `stage_run_id` khi đánh giá lại gate.
- `node tests/integration/load_bearing_rules_test.mjs` → 2/2 pass (R1–R21).

## Lỗi đã sửa sau rà soát độc lập (Staff-2 & QA)

- Giữ `ActiveStageRunID` ở run terminal để gate thứ hai mở đúng §5.4; `StateRunning` nạp lại stage run đó.
- Foreman turn lấy candidates theo `Purpose` (`entry`→`Compiled.Start`, else→`Stages[current_stage].To`), giữ `gateName` khi retry, dùng `stage_run_id` của stage thật cho `gate_decisions`/evidence.
- `svcGateOverride` duyệt từng gate theo `GateOrder` thay vì gọi `LatestGateDecision(..., "")` (luôn nil trên Postgres).
- `svcStageTimeoutBlock` bỏ qua nếu `ClaimStageRunTerminal` trả nil (run vừa xong); `svcTransition` giữ `from_state` thật.
- Clamp `BudgetUSD` theo `x-aegis.budget.maxUsdPerTask`; followup bắt buộc tăng trần; `svcPollPendingGates` không return sớt giữa vòng lặp.
- Validate `pr_url` (`https://`, ≤512), `branch`, `head_sha` (40-hex) trước khi ghi `wi.Result` (F16-F3).
- Map sentinel `workitem` sang 404/409/422 trên MCP; set `audit.workspace_id` từ factory/work item thật; chặn tạo `Action="factory.gate"` qua `POST /approvals`_generic (F16-F1).
- Sửa luôn lỗi build baseline `cmd/gatewayd` do thiếu `internal/audit/batching.go` (nay build sạch).

## Chưa kiểm chứng / việc còn lại

1. **Postgres thật:** không có `AEGIS_TEST_PG`/`AEGIS_PG_DSN` → chưa apply `0017` trên DB sạch, chưa test trigger/unique/FK/seq/CAS/concurrent; `store_pg_test.go` phần integration tự skip. Service hiện chưa bọc `Lock→Save→AppendEvent` trong một transaction và `Save` chưa CAS `state_version` (Staff-2 #3) — cần làm trước production.
2. **NATS & approval CAS:** tap chỉ bật với `tls://` + credentials (F16-F5); bus plaintext dùng tick reconcile. `ApprovalStore.Update` chưa CAS tx chống race approve/auto-deny (F16-F2), gate hook trong `gatewayd` là wrapper sau persist + tick safety net.
3. **Chính sách Q2/Q3/Q4:** `PrincipalID=system:foreman` (người tạo tự duyệt gate được, đúng thiết kế §6 nhưng cần member xác nhận); `done` reopen vô hạn chưa giới hạn; gate expiry reissue chưa có `max_gate_cycles` backoff.
4. **`-race`:** Windows host lỗi header gcc/mingw64 (`avxneconvertintrin.h`), cần CI Linux.
5. **Baseline còn lại (`go test ./...` chưa toàn xanh):** `tests/unit/gateway/automation_routes_test.go:34` thiếu đối số `RegisterAutomationRoutes`; `internal/router/p2f5b_admin_endpoints_test.go:66` `GET /admin/` 404 do thiếu `admin-console/dist`; `tests/integration/policy_wired_test.mjs` cần `grep` trên PATH.
6. **Artifact không thuộc F16 trong working tree:** `aegis-cli.exe`, `gatewayd.exe`, `microsoft_ai_agent_platform_vi.html` (không xóa vì không rõ nguồn gốc).
