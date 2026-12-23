# F21 — HTTP routes + MCP + Console handoff

> Lane **F21 HTTP routes + MCP + console** against `docs/superpowers/specs/2026-12-23-aegis-f21-workspace-apps-workflows-design.md` §5.2, §5.3, §6, §7.
> Không commit/push; không đụng `cmd/gateway*`, migration `0022`/`0023`, `internal/workspace/**`, `docs/architecture/load-bearing-rules.md`, `progress.md`.

## Files shipped

| Area | File |
|---|---|
| HTTP + preview proxy | `internal/router/workspace_f21_routes.go` (`F21Deps`, `F21Backend`, `F21DepsFromBackend`, `RegisterWorkspaceF21Routes`) |
| MCP | `internal/router/mcp_workspace_f21.go` (`RegisterF21MCPTools`) |
| Tests | `internal/router/workspace_f21_routes_test.go` (helpers prefix `f21`) |
| Console API | `admin-console/src/api/workspace.ts` |
| Console UI | `admin-console/src/screens/WorkspaceApps.tsx`, route `workspaces/:id/apps` in `admin-console/src/App.tsx` |
| Console tests | `admin-console/tests/unit/WorkspaceApps.test.tsx` |

## Route surface (all behind `auth.RequireBearerHandler` + `audit.RecordMiddlewareFor` + workspace scope)

- `GET/POST /api/v1/org/connections` — org admin only; allowlist DTO, no `secret_ref`/secret value.
- `GET/POST /api/v1/workspaces/:id/connections` — scope 404; bind requires org admin (403 `admin_required`) and active org connection; body `workspace_id` khác `:id` → 404.
- `GET/POST /api/v1/workspaces/:id/tables`, `POST .../tables/:slug/import`, `GET/POST/PATCH/DELETE .../tables/:slug/records`, `POST .../fields/:fid/test-sample` (capped ≤5 records, `422 sample_limit_exceeded`).
- `GET/POST /api/v1/workspaces/:id/db-snapshots`, `POST .../db-snapshots/:sid/restore` (`preview:true` không ghi; restore thật bắt buộc `safety_snapshot_id` từ core, else `500 safety_snapshot_missing`), `POST /api/v1/workspaces/:id/clone` (LUôn trả `automation_status:"unpublished"`).
- `GET/POST/DELETE /api/v1/workspaces/:id/outbound-webhooks` — SSRF guard: non-HTTPS, loopback/private/link-local/metadata IP hoặc DNS resolve vào dải cấm → `422 ssrf_blocked`; dev-only `F21Deps.AllowInsecureWebhooks` cho phép `http://127.0.0.1`.
- `POST /api/v1/workspaces/:id/security-scans`, `GET .../security-scans/:scan_id`, `POST .../findings/:fid/fix|ignore|reopen` — `ignore` thiếu `reason` → `400 reason_required`, không đổi finding; audit `security.finding.ignored` / `.reopened` / `.fix_requested`.
- `GET /preview/:art_id/*` (và `/preview/:art_id`) — bearer auth + audit, `X-Content-Type-Options: nosniff`, `Cache-Control: private, no-store`; scope `private` (creator/admin), `team` (workspace member), `public` (chỉ khi `Published == true`); **không forward `Authorization`**; chỉ proxy qua `tunnel_id` đã đăng ký (`IsTunnelRegistered`), không proxy URL tuỳ ý.

Mọi response dùng DTO allowlist: `secret_ref`, secret value và `ws_db_snapshots.storage_key` không bao giờ xuất hiện.

## Gateway wiring cho lead

1. Implement `F21Backend` (6 interface nhỏ: `F21ConnectionStore`, `F21DataStore`, `F21BackupStore`, `F21WebhookStore`, `F21SecurityStore`, `F21PreviewProvider`) trên lane core `internal/workspace/**`, rồi trong `cmd/gateway/main.go`:
   `deps := router.F21DepsFromBackend(core); deps.Now = time.Now; router.RegisterWorkspaceF21Routes(app, idp, ledger, deps)`.
   Có thể gán riêng từng interface nếu core chưa sẵn sàng; field nil chỉ trả `503` cho nhóm route tương ứng.
2. `router.RegisterF21MCPTools(mcpReg, deps)` **trước** `RegisterMCPToolRoutesWithPolicy(app, idp, mcpReg, gate)` để PolicyGate R13 áp dụng cho 3 tool.
3. Thêm rule vào `deploy/aegis_permissions.yaml`: `allow` cho `aegis_ws_table_list`/`aegis_ws_record_query`, và `allow` hoặc `ask` tuỳ chính sách cho `aegis_ws_record_upsert` (mặc định fail-closed `ask` → 202 kèm `approval_id`).
4. Ghim link navigate tới `/admin/workspaces/:id/apps` trong `AppShell` nếu cần (không nằm trong lane files).
5. Preview proxy cần core cung cấp `GetArtifact` (kèm `scope`, `published`, `creator_id`, `tunnel_id`) + `IsTunnelRegistered` + `Proxy`; đăng ký tunnel nội bộ trước khi artifact `preview_url` được phục vụ.

## MCP error map & scope

- Workspace lấy từ `auth.PrincipalFromContext(ctx).Workspaces[0]`, **không đọc `workspace_id` từ args**; `sanitizeMCPArgs` chặn `workspace_id` ngoài principal với 404.
- Invalid args → `-32602: invalid params` (HTTP 400); unknown/cross-workspace/table missing → `errMCPNotFound` (HTTP 404); `access_policy` từ chối (`mcp:false`, `access:"deny"`, `agents:false`, `read_only:true`) → `*definition.GitError` 403 `forbidden`.

## Verification

- `& 'C:\Go\bin\go.exe' build ./internal/router/... ./cmd/gateway/...` — PASS
- `& 'C:\Go\bin\go.exe' test -count=1 -run 'TestF21' ./internal/router/... ./tests/integration/...` — PASS (6 test trong `internal/router`; `tests/integration` hiện chưa có test `TestF21`)
- `npx vitest run tests/unit` — 19/19 PASS (gồm 2 case `WorkspaceApps.test.tsx`); `npx tsc --noEmit -p tsconfig.json` — PASS

## Điểm chưa chắc / cần lead xác nhận

- `F21Deps` là struct các interface tối thiểu, **chưa** gắn với implementation `internal/workspace/**` (lane core chưa tồn tại tại thời điểm viết); core `RestoreSnapshot` phải tự chụp `pre_restore_safety` và trả `SafetySnapshotID`, `FixFinding` phải tạo `wi_` qua `workitem.Service.Create`.
- `preview` scope `public` vẫn yêu cầu bearer auth (theo yêu cầu lane), khác câu hỏi mở §10.3 của spec về public không đăng nhập; nếu lead chọn public ẩn danh thì cần đổi middleware `/preview`.
- `f21MCPWorkspace` lấy `Workspaces[0]`; principal có nhiều workspace cần core/lead quyết định workspace mặc định hoặc thêm selector có kiểm soát.
- SSRF DNS check fail-closed (`422`) khi resolver lỗi; cân nhắc Cho phép cấu hình resolver nội bộ nếu môi trường production chặn DNS egress.
