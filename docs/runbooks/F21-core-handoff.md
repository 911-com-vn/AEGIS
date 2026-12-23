# F21 — Workspace Business Systems, Workflow DX & Security Scan (Core handoff)

> Lane **F21 lõi** implementation against `docs/superpowers/specs/2026-12-23-aegis-f21-workspace-apps-workflows-design.md` (§§1–10) and contract anchors **R33–R36**.
> No commits/pushes. Shipped migrations `0005`–`0021` and `0022_*` untouched; `cmd/gateway*`, `internal/router/*`, `docs/architecture/load-bearing-rules.md`, `docs/superpowers/specs/2026-12-22-aegis-software-factory-progress.md` untouched.

## Shipped in this lane

| Area | Files |
|---|---|
| Schema | `db/migrations/0023_workspace_apps_workflows.sql` — up-only, 1 `BEGIN`/`COMMIT`, đúng 10 bảng §4, CHECK/UNIQUE/index nội bộ, **không FK chéo F15–F22** |
| 3-tier integrations (R33 / D3) | `internal/workspace/connections/{types,store,service,service_test}.go` |
| Dynamic DB (D1/D5/D8) | `internal/workspace/data/{types,compute,store,service,ai,service_test}.go` |
| Backups & Safe Clone (D9 / R36) | `internal/workspace/backups/{types,store,service,service_test}.go` |
| Security Scan (R34 / D6) | `internal/workspace/security/{types,store,scanner,service,service_test}.go` |
| Outbound Webhooks (§5.4) | `internal/workspace/webhooks/{types,store,guard,service,service_test}.go` |
| Preview Proxy (F20.1 / §5.3) | `internal/workspace/preview/{types,store,service,service_test}.go` |
| 4 Agent Modes (R35 / D4) | `internal/workspace/agentmode/{types,store,service,service_test}.go` |
| Shared ID helper | `internal/workspace/{ids,ids_test}.go` |
| Integration tests | `tests/integration/f21_{connections,dynamic_db,security_scan,webhooks_preview}_test.go` |

Mỗi package con đều có cả **in-memory store** (deterministic, dùng cho dev/tests) lẫn **Postgres store** (pgxpool) + unit test.

## Design invariants enforced

- **R33 / F21-D3:** `org_connections.secret_ref` chỉ nhận `vault:|env:|kms:` (từ chối plaintext qua `redact.Blocked`); `OrgConnectionDTO`/`WorkspaceConnectionDTO` không bao giờ trả `secret_ref` hay secret value; `Checker.CanGrant` bắt buộc org-admin + khớp tenant workspace đích; non-admin không bind được connection sang workspace khác; `Resolver` fail-closed khi `status != active` hoặc secret thiếu (hook `paused_connection`).
- **F21-D1/D5/D8 / Z1–Z2:** `Table/Field/Record` scoped `workspace_id`, cross-workspace → `not_found` (404). Kiểu tất định `formula|lookup|rollup|user|auto_id` tính bằng parser/aggregator thuần Go, **0 token**. `ai_autofill` mặc định `model:"tier:mini"`, `auto_run:false`, bắt buộc `test-sample` ≤ 5 record thành công trước khi bật `auto_run`; budget task `tsk_ws:<workspace_id>:<record_id>`. Ghi record + `ws_change_outbox` trong **cùng transaction**; `Dispatcher` phát `db.record.<op>` (`db_change`) tới sink F19/webhook với cờ `skip_ai_fields=true` trên bản update của AI để chống vòng lặp; lỗi AI/sink **không** rollback record. CSV import tối đa 10.000 dòng.
- **F21-D9 / R36:** `Snapshot`/`Restore` hỗ trợ `preview:true` (không ghi); restore luôn chụp `pre_restore_safety` trước `ReplaceWorkspace`; `pre_agent_bulk_<run_id>` sẵn sàng cho bulk write. `Clone` tách `copy_records`/`copy_history`, remap ID + link field, và mọi automation clone bị ép `enabled=false` (`UnpublishedClone`).
- **R34 / F21-D6:** `workspace_security_scans.profile` CHECK `= 'readonly'`; `ReadonlyScanner` phân tích in-memory (không ghi worktree), findings có severity `critical|high|medium|low` + `file_path`/`line_no`; `Fix` gọi `workitem.Service.Create` thật và gắn `fix_work_item_id`; `Ignore` bắt buộc `reason` (nếu thiếu → `reason_required`, không đổi trạng thái) + audit `security.finding.ignored`; `Reopen` audit `security.finding.reopened`, command đi qua `internal/redact`.
- **§5.4:** `X-AEGIS-Signature: v1=<hex>` ký HMAC-SHA256 bằng `integration.NewVerifier(SchemeAegisV1, secret).Sign` trên raw payload đã redact qua `internal/redact`; retry 5 lần exponential backoff; `Guard` chặn non-HTTPS, userinfo, hostname nội bộ, `127.0.0.1`, `169.254.169.254`, `10.0.0.0/8`, `172.16/12`, `192.168/16`, IPv6 loopback/link-local/ULA **cả lúc đăng ký lúc gửi** (kèm DNS guard chống rebinding); DTO ẩn `secret_ref`.
- **F20.1 / §5.3:** scope `private|team|public`, `public` chỉ khi admin publish rõ ràng (`PublishedBy`); chỉ forward tới `Upstream` đã đăng ký (tunnel/sandbox), không proxy URL tuỳ ý từ request; auth + `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Cache-Control: private, no-store`, CSP.
- **R35 / F21-D4:** `chat`/`plan` = `readonly`, từ chối mọi `risk != read` (`worktree_write_denied`); `plan` bắt buộc artifact `plan` + `factory.gate`; `build` = Profile B + Approval Broker cho `write.shared`/`destructive`; `auto` = Profile B + `isolation:"sandbox"` + hard budget, nhưng `destructive` **vẫn** tạo pending approval qua Approval Broker (S4/S7).

## Wiring cần lead (shared files không đụng)

1. `cmd/gateway/main.go`: khởi tạo các service `internal/workspace/*` với `pgxpool` (`NewPostgresStore` cho từng package) và `queue.Scheduler` / `workitem.Service` / `audit.Ledger` có sẵn.
2. `internal/router/*`: đăng ký route `/api/v1/org/connections`, `/api/v1/workspaces/{id}/{connections,tables,records,db-snapshots,clone,security-scans,outbound-webhooks}` và `/preview/{art_id}/*` sau auth + audit group `/api/v1` (R1); map lỗi `ssrf_blocked → 422`, `reason_required → 400`, cross-workspace `not_found → 404`.
3. Nối `data.Dispatcher.Sinks` với F19 automation engine (`trigger_kind='db_change'`) và `outbound_webhooks` dispatcher; nối `Security.StartScan` với readonly worker + F18 scorer; nối `data.Service.AI` với F17 `tier:mini` inference có `TryCharge`.
4. Cập nhật `docs/architecture/load-bearing-rules.md` R33–R36 `Enforced by` trỏ tới 4 file `tests/integration/f21_*_test.go`, sau đó chạy `node tests/integration/load-bearing-rules_test.mjs`.

## Điểm chưa chắc / deferred

- **Live Postgres:** chưa có `AEGIS_PG_DSN` trong môi trường này nên các `PostgresStore` chưa được chạy thật trên DB; chỉ biên dịch + kiểm chứng bằng in-memory stores và static check migration shape.
- **Preview upstream registry:** `PostgresStore` lưu target scope/publish trong `0021.artifacts.meta` (không thêm bảng ngoài §4); danh sách upstream tunnel/sandbox do runtime đăng ký in-memory theo vòng đời sandbox — cần lead nối với sandbox manager.
- **Snapshot blob production:** dùng `FSBlobStore` (`AEGIS_WS_SNAPSHOT_DIR`) hoặc BlobStore/S3 do lead cấu hình; `MemoryBlobStore` cho dev/tests.
- **Console UI / MCP tools** và `resume_from_stage` (F21-D7) thuộc lane khác; không nằm trong phạm vi F21 lõi này.

## Verification (chạy thật 2026-12-23)

- `& 'C:\Go\bin\go.exe' build ./internal/workspace/...` — **PASS**
- `& 'C:\Go\bin\go.exe' test -count=1 ./internal/workspace/...` — **PASS** (8 packages)
- `& 'C:\Go\bin\go.exe' test -count=1 -v -run '^TestF21' ./tests/integration/...` — **PASS** (8/8 F21 tests)
- `& 'C:\Go\bin\go.exe' test -count=1 ./internal/workspace/... ./tests/integration/...` — **PASS** (2 lần liên tiếp). Lưu ý: trong các lần chạy trung gian trước khi ổn định môi trường, `tests/integration` từng có failure **pre-existing/flaky** ở lane Delta (`f17_f20_delta_*`, `f19_delta_*`, `f20_delta_*`, do shared fixture/clock); không thuộc lane F21 và không bị sửa.
