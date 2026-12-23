# Bàn giao triển khai F15 — Factory Definition as Code (2026-12-22)

Scope v1 đã được duyệt (`channel` AEGIS, message `e25eb787...`); dùng mặc định đề xuất cho Q1–Q9. Repo `C:\AEGIS`. Không commit/push.

## Đã triển khai (T1–T13)

| Task | Kết quả | File chính |
|---|---|---|
| Nền | Pin Open Factory Spec v0.2.0 (commit `131a6e04...`), 12 schema + SPEC.md/LICENSE, bảng sha256 | `internal/factory/definition/schemas/`, `docs/vendor/open-factory-spec/` |
| T1–T6 | API `Load/Validate/Parse/Hash`, pipeline L0–L4, schema 2020-12 embed + map `path:line:col`, registry `x-aegis`, canonical hash, `Summary`, `ValidatorVersion=f15.1` | `internal/factory/definition/{types,loader,schema,errors,refs,validate,xaegis,hash,summary}.go` |
| T7 | Migration `0016_factories.sql` (bảng `factories`, `factory_definitions`, trigger chặn UPDATE/DELETE/TRUNCATE, FK deferrable, ULID Crockford 26), `PostgresStore` + `CreateFactoryTx` | `db/migrations/0016_factories.sql`, `internal/factory/definition/store.go` |
| T8 | 7 route `/api/v1/factories...`, auth + audit group, human-only mutation, workspace 404, 413/422/409/404/401/403, CAS, no-op cùng sha, rollback, sync manual/on_merge | `internal/router/factory_routes.go`, nối tại `cmd/gateway/main.go` |
| T9 | Git adapter GitHub: chỉ `github.com:owner/repo`, chặn SSRF/redirect lạ, token env server-side, commit reachable, pin commit, cap tree | `internal/factory/definition/git.go` |
| T10 | 2 MCP tool read-only `aegis_factory_list`, `aegis_factory_validate`, KHÔNG có tool apply; fix F3 gắn principal xác thực vào context và sanitize gate args | `internal/router/mcp_factory.go`, `internal/router/mcp_tools.go`, `internal/auth/identity.go` |
| T11 | `aegis factory validate <path>` offline, exit 0/1/2, `--json`, `--github-annotations`, `--quiet`, `--max-errors` | `cmd/aegis-cli/factory.go`, `cmd/aegis-cli/main.go` |
| T12 | 244 file fixture (4 cây valid, 60 case invalid + expected.json), `fixtures_test.go`, test chấm R16/R17 | `internal/factory/definition/testdata/`, `internal/factory/definition/fixtures_test.go`, `tests/integration/factory_definition_{authz,immutability}_test.go` |
| T13 | R16–R18 + `Enforced by`, runbook, workflow mẫu, rà soát bảo mật F1–F7 | `docs/architecture/load-bearing-rules.md`, `docs/runbooks/factory-definition.md`, `docs/runbooks/factory-pr-check.workflow.example.yml`, `docs/security/factory-f15-security-review.md` |

## Kiểm chứng đã chạy

- `C:\Go\bin\go.exe build ./internal/... ./cmd/aegis-cli/... ./cmd/gateway/...` → exit 0.
- `C:\Go\bin\go.exe test -count=1 ./internal/factory/definition/... ./cmd/aegis-cli/... ./cmd/gateway/... ./tests/integration/...` → xanh.
  - `fixtures_test.go`: 66 PASS / 9 SKIP / 0 FAIL (4 mã chưa emit E0525/E0527/E0528/E0529 + E0104 vượt cap; CRLF cùng sha256 `a213433b...`).
  - `tests/integration`: 15 hàm F15 PASS, 1 SKIP (`TestFactoryDefinitionsAreImmutableOnPostgres` thiếu DB).
  - `internal/router` lọc `Factory|MCP|Policy|Auth` → PASS.
- `node tests/integration/load_bearing_rules_test.mjs` → 2/2 pass (R16–R18 có artifact thật).

## Lỗi đã sửa sau rà soát độc lập

- **Cao (QA/R17):** `factoryErr` từng trả `nil` sau khi ghi response, làm mọi guard `if err != nil` là code chết → đổi sang `factoryHTTPError` + `factoryHandler` ghi response một lần.
- **Cao:** `POST /factories` chặn `on_merge` cho git factory; bỏ check, chỉ `managed` bắt buộc `manual`.
- **Cao:** `POST /factories` kèm definition thiếu `opts.WorkspaceID`, không đối chiếu alias, tạo factory ngoài tx → thêm `CreateFactoryTx`, gộp create+snapshot+active pointer vào 1 tx, check alias, trả `active`.
- **Cao:** `/validate` nhận `options` từ client có thể nâng mọi cap → chỉ cho phép `MaxErrors <= 1000`, giữ cap bảo vệ.
- **Trung bình:** cho phép rollback trên git factory (không gửi `git_commit` theo CHECK §7); no-op chỉ áp khi `expected_active_id` khớp để CAS vẫn trả 409; `/definitions` hỗ trợ `definition_id`, sửa `include=summary`, thêm `validator_version`/`message`; `sanitizeMCPArgs` kiểm workspace không phụ thuộc `len(p.Workspaces)`, map `*definition.GitError` đúng 422/502 trên MCP; `f.Path==""` → 400, `git_repo` sai → `git_repo_invalid`, `BodyLimit` 10 MiB trong gateway; audit middleware đọc `audit.workspace_id` từ Locals; `sync` lưu đúng `ref` override.

## Chưa kiểm chứng / việc còn lại

1. **Postgres thật:** không có `AEGIS_TEST_PG`/`AEGIS_PG_DSN` nên chưa chạy apply `0016` trên DB sạch, trigger UPDATE/DELETE/TRUNCATE, FK deferrable, seq/CAS/concurrent apply. Cần CI có Postgres.
2. **`-race`:** trên máy Windows này lỗi build `runtime/cgo` do header mingw64 gcc 15.2.0 (`avxneconvertintrin.h: unknown type name '__m128bh'`), không phải lỗi code Go; cần xác nhận trên CI Linux.
3. **Wiring binary:** `cmd/gateway/main.go` đã nhận `FactoryStore`/`FactoryGit`, nhưng `cmd/gatewayd/main.go` chưa tạo `pgxpool` + `PostgresStore` + `NewGitClient()` để mở mặc định 7 route và 2 MCP tool.
4. **Rủi ro bảo mật còn mở (docs/security/factory-f15-security-review.md):** F1 (`W0304` chỉ warning nên giá trị secret trong `mcpServers.*.env/headers` vẫn vào snapshot `files`), F2 (chưa có allowlist repo theo workspace lúc `POST /factories`). F3 đã sửa, F4/F7 đã giảm thiểu.
5. **Mâu thuẫn spec §12 vs D-F15-7:** `valid/full` có `imports/` nên kỳ vọng đúng 1 lỗi `E0410_IMPORT_UNRESOLVED`; `valid/full-no-imports` là cây xanh dùng cho unit test.
6. **Lỗi có sẵn ngoài phạm vi F15 (baseline trước khi sửa, `go test ./...` chưa toàn xanh):**
   - `cmd/gatewayd/main.go:209` undefined `audit.NewBatchingLedger`/`DefaultBatchSize`/`DefaultBatchWait`.
   - `tests/unit/gateway/automation_routes_test.go:34` thiếu đối số `RegisterAutomationRoutes`.
   - `internal/router/p2f5b_admin_endpoints_test.go:66` `GET /admin/` 404 do thiếu `admin-console/dist`.
   - `tests/integration/policy_wired_test.mjs` gọi `grep` không có trên PATH (có tại `C:\Program Files\Git\usr\bin\grep.exe`); với `grep` trên PATH thì R13 pass.
