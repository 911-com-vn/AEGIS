# Bản đồ Dependency & Blast Radius — phục vụ refactor

> **Ngày tạo:** 2026-12-24 · **Commit:** `e07801b` · **Công cụ:** `gitnexus 1.4.7` (analyze + cypher + impact), `go 1.27.1` (`go list -json`)
> **Phạm vi:** toàn repo AEGIS (Go 54 package, node-daemon, admin-console)
> **Mục đích:** trả lời hai câu hỏi trước khi sửa code — *đụng vào đâu thì vỡ chỗ nào*, và *thứ tự nào an toàn*.

---

## 0. Độ tin cậy của từng lớp dữ liệu (đọc phần này trước)

| Lớp | Nguồn | Độ tin cậy | Ghi chú |
|---|---|---|---|
| Package import graph | `go list -json ./...` | **Cao** (trình biên dịch là nguồn chuẩn) | Dùng cho fan-in/fan-out, blast radius, cycle |
| Symbol-level blast radius | `gitnexus impact` | **Trung bình** | Chính xác với symbol export, tên duy nhất; **mù với method unexported**, dễ resolve nhầm tên trùng |
| File-level IMPORTS | `gitnexus cypher` | **Thấp** (heuristic) | Đã chứng minh có cạnh sai — xem `4. Không dùng để kết luận cycle |
| Execution flows | `gitnexus` Process nodes | Tham khảo | 300 flow, `stepCount` tối đa 6 |

**Kết luận:** mọi quyết định refactor ở mức *package* phải dựa trên `go list`; `gitnexus impact` chỉ để *gợi ý* và luôn phải kiểm chứng bằng `grep` khi symbol là method unexported.

---

## 1. Số liệu nền

**GitNexus index** (`.gitnexus/`, 91 MB, đã gitignore): 1.346 file · 11.271 node · 36.358 edge · 504 community · 300 process · embeddings off.

**Go package graph** (`go list`): **54 package** · **141 cạnh import production** · 123 cạnh import chỉ từ test · **0 cycle** (production lẫn kể cả test).

---

## 2. Bảng blast radius theo package

`blastProd` = số package (production) phụ thuộc **bắc cầu** vào package này — đổi ở đây thì phải rà soán chừng ấy package. `blastAll` = tính cả package chỉ import từ test.

| Package | File | Test file | fanIn | fanOut | blastProd | blastAll |
|---|---|---|---|---|---|---|
| `internal/auth` | 8 | 3 | 14 | 0 | **25** | 29 |
| `internal/redact` | 3 | 4 | 9 | 0 | **20** | 24 |
| `internal/factory/definition` | 11 | 7 | 11 | 0 | **17** | 21 |
| `internal/audit` | 6 | 4 | 10 | 2 | **17** | 21 |
| `internal/capability` | 7 | 3 | 7 | 1 | **17** | 22 |
| `internal/cluster` | 22 | 14 | 4 | 0 | **16** | 20 |
| `internal/queue` | 9 | 8 | 9 | 1 | **15** | 19 |
| `internal/factory/blueprint` | 4 | 2 | 2 | 1 | 13 | 17 |
| `internal/factory/workitem` | 9 | 4 | 7 | 5 | 12 | 16 |
| `internal/budget` | 12 | 9 | 6 | 0 | 9 | 15 |
| `internal/workspace` | 1 | 1 | 7 | 0 | 8 | 9 |
| `internal/factory/integration` | 17 | 4 | 5 | 2 | 8 | 12 |
| `internal/automation` | 24 | 13 | 4 | 3 | 6 | 11 |
| `internal/factory/selfimprove` | 11 | 5 | 3 | 6 | 6 | 9 |
| `internal/approval` | 15 | 13 | 3 | 2 | 5 | 5 |
| `internal/factory/worker` | 20 | 11 | 3 | 3 | 5 | 12 |
| `internal/factory/eval` | 12 | 6 | 2 | 7 | 5 | 11 |
| `internal/router` | **48** | 28 | 4 | **25** | **4** | 8 |
| `internal/workspace/routeadapter` | 1 | 0 | 1 | 9 | 1 | 34 |
| `cmd/gateway` | 2 | 1 | 1 | 14 | 1 | 27 |
| `cmd/gatewayd` | 2 | 0 | 0 | **25** | **0** | 38 |

**Đọc bảng này thế nào:** `internal/auth` có blast 25/54 package (46%) trong khi chỉ 8 file và **không phụ thuộc ai** (`fanOut 0`) — đây là lõi thật sự: nhỏ, không thay thế được, ai cũng dùng. `internal/router` ngược lại: 48 file, phụ thuộc 25 package, nhưng chỉ **4 package** phụ thuộc vào nó → tách/restructuring ở đây rủi ro thấp.

### 2.1. Ai phụ thuộc trực tiếp vào lõi

| Package lõi | blast | Phụ thuộc trực tiếp (production) |
|---|---|---|
| `internal/auth` | 25 | cmd/gateway, cmd/gatewayd, audit, authz, capability, factory/selfimprove, router, workspace/{agentmode,connections,data,preview,routeadapter,security,webhooks} |
| `internal/redact` | 20 | audit, factory/{artifact,eval,integration,integration/github}, router, workspace/{connections,security,webhooks} |
| `internal/factory/definition` | 17 | cmd/aegis-cli, cmd/gatewayd, automation, factory/{blueprint,eval,metrics,selfimprove,worker,workitem}, router, workspace/security |
| `internal/audit` | 17 | cmd/aegis-cli, cmd/gateway, cmd/gatewayd, approval, factory/{artifact,eval,selfimprove,workitem}, router, workspace/security |
| `internal/capability` | 17 | cmd/aegis-cli, cmd/gatewayd, approval, factory/{selfimprove,workitem}, router, workspace/agentmode |
| `internal/queue` | 15 | cmd/gateway, cmd/gatewayd, automation, factory/{eval,selfimprove,workitem}, router, workspace/{agentmode,security} |
| `internal/cluster` | 16 | cmd/gateway, cmd/gatewayd, queue, router |
| `internal/factory/workitem` | 12 | cmd/gateway, cmd/gatewayd, factory/{eval,integration,worker}, router, workspace/security |
| `internal/router` | 4 | cmd/gateway, cmd/gatewayd, workspace/routeadapter, tests/lint/cmd/mcp_schema_emit |

---

## 3. Blast radius ở mức symbol (`gitnexus impact -d upstream --depth 3`)

| Symbol | File | impactedCount | direct | modules | processes | Risk (theo tool) |
|---|---|---|---|---|---|---|
| `HasWorkspaceAccess` | internal/auth/identity.go | **118** | 36 | 12 | 20 | CRITICAL |
| `RequireBearerHandler` | internal/auth/middleware.go | 20 | 18 | 5 | 20 | CRITICAL |
| `RecordMiddlewareFor` | internal/audit/middleware.go | 15 | 13 | 5 | 20 | CRITICAL |
| `RegisterRoutes` | internal/router/http_router.go | 2 | 1 | 2 | 6 | CRITICAL |
| `NewApp` | cmd/gateway/main.go | 1 | 1 | 1 | 3 | HIGH |
| `Compile` | internal/factory/blueprint/compile.go | 5 | 5 | 0 | 0 | MEDIUM *(partial)* |
| `svcTransition` | internal/factory/workitem/service_impl.go | **0** | 0 | 0 | 0 | LOW — **sai** |
| `Prepare` | — | 0 | 0 | 0 | 0 | LOW — **resolve nhầm** |

**Ba cảnh báo về công cụ (đã kiểm chứng):**

1. `svcTransition` được tool báo **0 caller / LOW**, nhưng `grep` cho thấy **16 call site** thật: `dispatch.go:95`, `driver.go:125,130,160,273,291,374,417,430,471`, `lifecycle.go:78,99,172,227,264,399`. → **Method unexported trên cùng struct là điểm mù của `impact`.** Đừng tin "LOW" cho nhóm này.
2. `Prepare` resolve sang `tests/integration/factory_definition_authz_test.go::Prepare` thay vì `internal/factory/worker/service.go::Prepare` → tên trùng thì impact trả sai đối tượng. Dùng `gitnexus context -f <file>` để lấy uid trước.
3. `Compile` trả `"partial": true` kèm lỗi `Write operations are not allowed. The pool adapter is read-only` → traversal dừng giữa chừng, số liệu thiếu.

**Hệ quả thực tế:** `HasWorkspaceAccess` là symbol nguy hiểm nhất đang thấy (118 node bị ảnh hưởng, 12 module, 20 flow). Mọi thay đổi contract của nó (ví dụ thêm scope `factory.read` — hiện *chưa được enforce* theo L17) sẽ chạm gần nửa codebase.

---

## 4. Chu trình (cycle): 0 thật, 2 giả

`go list` → **0 cycle** ở cả production lẫn khi tính cả test import. R15 ("zero import cycles") **đúng**.

Nhưng đồ thị IMPORTS của GitNexus báo **2 SCC package**, cả hai là **artifact của indexer**:

| SCC báo cáo | Vì sao là giả |
|---|---|
| `factory/definition` ↔ `budget` ↔ `knowledge` | Indexer sinh cạnh `internal/budget/*` → `internal/factory/definition/errors.go` và `definition/schema.go` → `knowledge/embed.go`. **Grep import thật: 0 match** cho cả hai chiều. Cạnh còn lại (`knowledge` → `budget`) chỉ đến từ `internal/knowledge/pg_test.go`. |
| `factory/integration` ↔ `automation` | Indexer **gộp subpackage `pgsource` vào package cha**. Thực tế: `automation` → `factory/integration` (`materialize.go:15`, `cron.go:14`, `automation_dx.go:11`) và `factory/integration/pgsource` → `automation` (`pg_automation_source.go:14`) là **hai package Go khác nhau** → không phải cycle. |

**Hai việc phải làm kèm:**

- CI job `graph-gate` đang chạy `gitnexus check --cycles --repo AEGIS` (`.github/workflows/ci.yml`) — **lệnh `check` không tồn tại trong gitnexus 1.4.7** (`error: unknown command 'check'`, đã chạy thử). Gate R15 hiện **không thực sự chạy**. Thay bằng script đọc `go list -json` + Tarjan (logic đã có trong `.gitnexus/map/go_graph.mjs`) sẽ vừa đúng vừa rẻ.
- Đừng dùng `gitnexus cypher` trên cạnh IMPORTS để kết luận kiến trúc; nó còn sinh cạnh vô lý kiểu `admin-console/vitest.config.ts` → `internal/config/config.go`.

---

## 5. Bề mặt ngoài Go

`node-daemon` (~90 module `.mjs`) và `admin-console/src` (97 file TS/TSX) **không** nằm trong `go list`. GitNexus có đồ thị file cho chúng (585 file có cạnh import trong toàn index) nhưng độ chính xác thấp hơn (`4). Với hai bề mặt này:

- Ranh giới đáng tin là **lint R14** (`tests/lint/no_direct_broker_calls.mjs`): docker chỉ ở `container.mjs`, spawn engine chỉ ở `executors/` + `agent-run.mjs` + `preflight.mjs`, đọc secret chỉ ở `env_allowlist.mjs`.
- Blast radius của `node-daemon/daemon.mjs` (888 dòng) là toàn bộ execution plane — mọi thay đổi ở đây cần chạy `node --test node-daemon/test-fixtures/*_test.mjs` (42 fixture).
- **Không có lint single-home tương đương cho phía Go** (3 chỗ tự `nats.Connect`, nhiều chỗ đọc `AEGIS_*_API_KEY`) — khoảng trống cần lấp nếu muốn refactor an toàn.

---

## 6. Thứ tự refactor đề xuất

**Đợt 0 — lá (blast 0–3, rủi ro thấp nhất):** `internal/workspace/{agentmode,backups,connections,data,preview,security,webhooks}`, `internal/factory/integration/{github,pgsource}`, `internal/knowledge/maintenance`, `internal/schemagen`, `internal/identity`, `internal/tls`, `internal/agentctl`. Dọn nợ, chuẩn hoá store/interface, thêm test — không ai phụ thuộc nên không sợ vỡ.

**Đợt 1 — tách god package (blast thấp, fanOut cao):**
- `internal/router` — 48 file, 28 file test, fanOut 25, chỉ 4 dependent. Nơi tốt nhất để cắt: gom 12 lần khai báo lại `app.Group("/api/v1", auth…, audit…)` về một group duy nhất (hiện `system_wiring_routes.go:42` **thiếu audit middleware**), tách nhóm route theo bounded context.
- `cmd/gatewayd` — fanOut 25, blast 0: composition root, thay bằng một lớp wiring/DI mà không ai phụ thuộc.
- `internal/workspace/routeadapter` — fanOut 9, blast 1.

**Đợt 2 — blast trung bình (6–16):** `automation`, `factory/selfimprove`, `budget`, `factory/workitem`, `factory/blueprint`, `queue`, `cluster`. Đây là lúc thêm bảng transition khai báo cho work item và sửa `Save` (`store_pg.go:426-451`, thiếu predicate `state_version`).

**Đợt 3 — lõi (blast 17–25), chỉ đổi qua contract + deprecation:** `auth` (25), `redact` (20), `factory/definition` (17), `audit` (17), `capability` (17). Mọi thay đổi ở đây phải đi kèm contract test, adapter giữ chữ ký cũ, và `gitnexus impact` + `grep` xác nhận.

**Nguyên tắc xuyên suốt:** đi từ lá vào lõi; mỗi đợt giữ `go build ./...` + `go test -race ./...` xanh; đợt sau chỉ bắt đầu khi đợt trước đã merge và index đã refresh.

---

## 7. Guardrails & lệnh tái sử dụng

```bash
# 1) Refresh index (~27s cho repo này)
gitnexus analyze            # ghi .gitnexus/, cập nhật block GitNexus trong AGENTS.md/CLAUDE.md

# 2) Package graph chuẩn (nguồn quyết định)
go list -json ./... > .gitnexus/map/golist.json
node .gitnexus/map/go_graph.mjs     # fan-in/fan-out, blast, Tarjan cycle -> .gitnexus/map/report_go.json

# 3) Blast radius mức symbol (luôn kiểm chứng bằng grep cho method unexported)
gitnexus impact -r AEGIS -d upstream --depth 3 "HasWorkspaceAccess"
gitnexus context -r AEGIS -f internal/factory/worker/service.go "Prepare"   # lấy uid khi tên trùng

# 4) Trước khi commit
go build ./... ; go test -race -count=1 ./... ; make lint
```

**Trước khi sửa bất kỳ symbol nào:** chạy `impact` **và** `grep` call site (nhất là method unexported), rồi báo cáo blast radius. **Trước khi commit:** `gitnexus detect_changes` (nếu dùng MCP) hoặc `git diff` + `go list` để chắc chỉ chạm phạm vi dự kiến.

---

## 8. Tác dụng phụ của lần `analyze` này

| Thay đổi | Trạng thái |
|---|---|
| `.gitnexus/` (91 MB: `lbug` + `meta.json`) | mới, **đã gitignore** (analyze tự thêm dòng `.gitnexus` vào `.gitignore`) |
| `AGENTS.md`, `CLAUDE.md` | **đã sửa** block GitNexus (số liệu cũ 3.501 symbol / 8.228 edge / 111 flow → 11.271 / 36.358 / 300; thêm mục "When Debugging" và "When Refactoring"). Phần *Spec-Driven Implementation Protocol (F15–F21)* **còn nguyên**. |
| `.gitignore` | thêm 1 dòng `.gitnexus` |
| `.claude/skills/gitnexus/` (6 SKILL.md) | mới, **chưa track** |

Nếu không muốn commit các thay đổi ở `AGENTS.md` / `CLAUDE.md` / `.gitignore`: `git checkout -- AGENTS.md CLAUDE.md .gitignore` (index trong `.gitnexus/` không bị ảnh hưởng).

---

## 9. Giới hạn

- Chưa chạy `go test ./...` (cần Postgres/pgvector), nên blast radius là **tĩnh**, chưa phản ánh độ phủ test thực tế.
- `blastProd` đếm *package*, không đếm *call site*; một package bị ảnh hưởng có thể chỉ dùng một hàm.
- Đồ thị file/symbol của GitNexus cho JS/TS chưa được kiểm chứng chéo; chỉ dùng tham khảo.
- Số liệu phản ánh commit `e07801b`; sau mỗi đợt refactor phải chạy lại `7.
