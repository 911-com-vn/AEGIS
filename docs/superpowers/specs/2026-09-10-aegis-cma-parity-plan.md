# AEGIS × Claude Managed Agents — Kế hoạch áp dụng các điểm CMA làm tốt hơn

> **Ngày:** 2026-09-10
> **Trạng thái:** đã thực thi (xem §7 để đối chiếu kết quả verify)
> **Nguồn CMA:** [launch blog](https://claude.com/blog/claude-managed-agents) ·
> [overview](https://platform.claude.com/docs/en/managed-agents/overview) ·
> [self-hosted sandboxes](https://platform.claude.com/docs/en/managed-agents/self-hosted-sandboxes) ·
> [self-hosted security](https://platform.claude.com/docs/en/managed-agents/self-hosted-sandboxes-security) ·
> [permission policies](https://platform.claude.com/docs/en/managed-agents/permission-policies) ·
> [budgets](https://platform.claude.com/docs/en/managed-agents/budgets) ·
> [engineering blog](https://www.anthropic.com/engineering/managed-agents)

## 0. Bối cảnh

Claude Managed Agents (CMA) ra mắt 2026-04-08, public beta. So với AEGIS, hai bên
hội tụ ở phần lớn primitive (sandbox, session log append-only, event/SSE, budget,
permission, memory, MCP, skills, schedule) nhưng CMA hơn ở bốn điểm **áp dụng được**
cho AEGIS. Kế hoạch này chỉ lấy đúng bốn điểm đó, kèm lý do và cách kiểm chứng.

Bốn điểm KHÔNG lấy, và vì sao — xem §6.

---

## 1. I1 — Hồi phục giữa dòng ở tầng session

### Vấn đề

Blog CMA: *"If the container died, the harness caught the failure as a tool-call error
and passed it back to Claude. If Claude decided to retry, a new container could be
reinitialized with a standard recipe"*. Nhờ vậy một sự cố hạ tầng không kết thúc session.

AEGIS hiện **không phân biệt được** hai loại kết thúc:

| Hiện tượng | Hệ quả hiện tại |
|---|---|
| Docker daemon chết / container bị OOM-kill / image lỗi | `eof` → `run.completed` với `exit_code` sai, run coi như xong |
| Agent tự thoát mã 1 | Giống hệt trường hợp trên |

Ngoài ra `streamWrapperEvents` **không bắt mã thoát của tiến trình con** — nó chỉ phát
`eof` khi stdout đóng, nên thông tin để phân loại bị mất ngay từ đầu.

### Thiết kế

1. `interceptors/wrapper.mjs`: bắt `exit`/`close` + `error` của child, phát
   `{ kind: "eof", code, signal, spawnError }`. Giữ nguyên hành vi cũ khi child
   không có sự kiện `exit` (test cũ vẫn xanh).
2. `run_recovery.mjs` (mới): hàm thuần `classifyExit({code, signal, spawnError, sawOutput})`
   trả về một trong ba:

| Kết quả | Điều kiện | Hành động |
|---|---|---|
| `success` | `code === 0` và không có signal | kết thúc |
| `infra_failure` | `spawnError`, hoặc `signal !== null`, hoặc `code ∈ {125,126,127,137,143}` **và** chưa có output nào | thử lại |
| `agent_failure` | còn lại | kết thúc, không thử lại |

   `125` = docker run lỗi, `137` = SIGKILL (thường OOM), `143` = SIGTERM.
   Điều kiện `sawOutput` là mấu chốt: agent đã chạy rồi mới chết ≠ hạ tầng hỏng.
3. Chính sách thử lại `RetryPolicy`: tối đa `maxAttempts` (mặc định 3), backoff
   lũy tiến có trần, **trần tổng thời gian** để không retry vô hạn.
4. `daemon.mjs`: vòng lặp dispatch container. Mỗi lần thử lại spawn container **mới**
   (`--rm` đã đảm bảo container cũ bị xoá) và truyền **cùng `AEGIS_SESSION_ID`**, nên
   hội thoại tiếp nối qua volume session + cờ resume của engine (§15.3) — đây chính là
   điểm tựa khiến retry có nghĩa.
5. Event mới (§5.2, thêm mới không phá v1.0):
   - `run.retry.attempted` — `{ attempt, max_attempts, reason, code, signal }`
   - `run.retry.exhausted` — `{ attempts, reason }`

### Test
`tests/integration/run_recovery_test.mjs`: phân loại đủ 3 nhánh, `sawOutput` đổi kết quả,
backoff tăng và bị chặn trần, `maxAttempts` chặn đúng, session id giữ nguyên qua các lần thử.

---

## 2. I2 — Ranh giới credential

### Vấn đề

Blog CMA: *"the tokens are never reachable from the sandbox where Claude’s generated code runs"*.
AEGIS không thể đạt mức đó — CLI agent **chính là** model client, nên nó buộc phải có
credential trong container. Nhưng có hai lỗ hổng áp dụng được:

1. **Allowlist quá rộng.** `daemon.mjs` dùng `pickEnv(/^(ANTHROPIC_|OPENAI_)/)` — khớp theo
   tiền tố, nên `ANTHROPIC_ADMIN_KEY`, `OPENAI_ORG_ID`, hay bất kỳ biến lạ nào cùng tiền tố
   đều bị đẩy vào container. Trong khi `engine_matrix.mjs` **đã có** `authEnv` khai báo
   chính xác từng engine cần gì. Hai nguồn sự thật đang lệch nhau.
2. **Secret rời khỏi ranh giới qua event stream.** Stdout của agent được forward nguyên văn
   vào envelope → NATS → gateway → SSE và **audit ledger**. Nếu agent in `env` (hoặc bị
   prompt injection dụ in), token đi thẳng vào sổ audit vĩnh viễn. Đây là rò rỉ thật, và
   `internal/redact` hiện chỉ chặn PII cho Knowledge Plane, không chặn secret trên đường event.

### Thiết kế

1. `executors/engine_matrix.mjs`: thêm `authEnvFor(engine)` trả về đúng danh sách `authEnv`
   của engine đó (cộng `DEEPSEEK_*` nếu engine gọi API trực tiếp).
2. `env_allowlist.mjs` (mới): `pickEngineEnv(engine, env)` chỉ lấy các key đã khai báo,
   cộng `AEGIS_ENGINE_EXTRA_ENV` (danh sách ngăn cách phẩy) cho deployment cần thêm có chủ đích.
   Không dùng prefix match nữa.
3. `secret_scrub.mjs` (mới): `createSecretScrubber(secrets)` → `scrub(text)`. Thay mọi lần
   xuất hiện của **giá trị secret đã biết** bằng `[REDACTED:<tên biến>]`. Chỉ thay giá trị
   thật (không thay theo mẫu), nên không có dương tính giả với văn bản thường.
   Bỏ qua secret ngắn (< 8 ký tự) để tránh thay bừa chuỗi phổ biến.
4. `daemon.mjs`: dùng allowlist thay `pickEnv`, và **scrub mọi dòng stdout trước khi** tạo
   envelope. Scrubber được tạo từ chính các secret vừa đưa vào container.

### Test
`tests/integration/env_allowlist_test.mjs`: biến ngoài khai báo bị loại (kể cả cùng tiền tố),
biến khai báo được giữ, engine lạ không rò biến của engine khác, extra env hoạt động.

`tests/integration/secret_scrub_test.mjs`: scrub đúng nhiều secret cùng lúc, không thay văn bản
thường, bỏ qua secret ngắn, xử lý chuỗi rỗng và giá trị trùng nhau.

---

## 3. I3 — Chi phí theo thời gian chạy

### Vấn đề

CMA tính budget theo **giá niêm yết liên tục**, gồm một dòng mà AEGIS hoàn toàn không có:
*"Session running time, at $0.08 per hour"*. AEGIS chỉ ghi `tokens` + `cost_usd` khi run
kết thúc — nên **một run treo 3 tiếng tốn 0 đồng trong sổ sách**, dù nó chiếm container,
CPU và chặn slot của node.

### Thiết kế

Đơn vị tiền của AEGIS là **phần mười cent** (`spent_cents`, tên cột giữ nguyên vì code đọc
theo tên — xem `0012_task_budget.sql`).

1. `internal/budget/runtime.go` (mới):
   - `RuntimeRate{TenthsPerHour int}` với `DefaultRuntimeRate = 800` (=$0.08/giờ, đúng mức
     CMA công bố, để so sánh được).
   - `(r RuntimeRate) Charge(d time.Duration) int` — làm tròn **lên** (`ceil`) để không bao giờ
     thu thiếu; trả 0 khi `d <= 0` hoặc rate 0.
   - `ChargeRuntime(ctx, b, taskID, d)` — tính tiền rồi gọi `TryCharge`, trả về số đã thu.
   - Chặn tràn số: chiều dài tối đa được kẹp trước khi nhân.
2. Interface mở rộng tách riêng `RuntimeChargeable` để **không phá** `TaskBudget` hiện có.
3. `db/migrations/0013_budget_runtime.sql`: thêm `runtime_ms BIGINT NOT NULL DEFAULT 0` và
   `runtime_charge_cents BIGINT NOT NULL DEFAULT 0` vào `task_budget`, để console tách được
   chi phí model và chi phí thời gian. Migration chạy một chiều, có `IF NOT EXISTS`.
4. `internal/budget/postgres.go`: thêm `AddRuntime(ctx, taskID, ms, tenths)` — một câu UPDATE
   cộng dồn cả hai cột, cùng transaction với `TryCharge` để không lệch sổ.

### Test
`internal/budget/runtime_test.go`: làm tròn lên đúng ở ranh giới, `d = 0`, rate 0, vài giờ
liên tục, chặn tràn, và tích hợp với budget in-memory (vượt limit → `ErrBudgetExceeded`).

---

## 4. I4 — Chính sách quyền khai báo

### Vấn đề

CMA cho khai báo `permission_policy` (`always_allow` / `always_ask`) **theo toolset ngay lúc
định nghĩa agent**, và mặc định **fail-closed cho MCP** (*"MCP toolsets default to always_ask.
This ensures that new tools added to an MCP server do not execute in your application without
approval"*). AEGIS chỉ có duyệt theo từng lệnh lúc chạy, không có tầng khai báo trước.

### Thiết kế

Theo đúng quy ước có sẵn của `internal/approval/routing.go` (file YAML + `Load*Config`):

1. `internal/approval/policy.go` (mới):
   - `PolicyConfig` đọc từ `aegis_permissions.yaml`, gồm danh sách `PermissionRule`.
   - `PermissionRule{Name, Tool, Match, Decision}`; `Decision ∈ {allow, ask, deny}`.
   - `Evaluate(tool, command) Decision` với thứ tự quyết định tường minh:
     1. rule khớp cụ thể nhất thắng (có `Match` > chỉ có `Tool` > `Tool == "*"`);
     2. cùng độ cụ thể thì `deny` > `ask` > `allow`;
     3. không rule nào khớp → **`ask`** (fail-closed, đúng tinh thần CMA).
   - `Validate()` từ chối decision lạ ngay lúc load, để lỗi cấu hình không âm thầm thành allow.
2. Không đổi schema, không đổi interface nào đang dùng — đây là tầng *trước* approval runtime.

### Test
`internal/approval/policy_test.go`: độ cụ thể thắng, hoà thì deny thắng, mặc định là ask,
`Validate` bắt decision sai, rule `*` hoạt động, config rỗng vẫn fail-closed.

---

## 5. Tài liệu

- `docs/architecture/AEGIS_PLATFORM_ARCHITECTURE.md`:
  - §5.2 thêm hai event `run.retry.attempted`, `run.retry.exhausted`;
  - §11.2.2 mới: ranh giới credential (allowlist theo engine + scrub trên đường event);
  - §10.4 mới: chi phí theo thời gian chạy;
  - §11.2.3 mới: hồi phục giữa dòng.
- `docs/architecture/aegis-container-agent-lessons.md`: sửa đoạn §1.1 còn in `IN_IMAGE`
  (hằng số đã bị thay bằng `runsInContainer()` từ `engine_matrix.mjs`).

---

## 6. Ngoài phạm vi, và vì sao

| Điểm CMA | Vì sao chưa làm |
|---|---|
| Tách harness ra khỏi container (brain/hands) | Đảo ngược mô hình thực thi của AEGIS (§15.3.1 "một run = một container one-shot"). Cần thiết kế lại toàn bộ đường dispatch; không phải một cập nhật. |
| Vault + proxy cho MCP OAuth | Cần một dịch vụ proxy mới. Chỉ có nghĩa khi MCP server cần OAuth; hiện MCP của AEGIS chạy nội bộ qua bin cài sẵn. |
| Memory store có version bất biến | AEGIS đã có audit ledger append-only; thêm version cho memory là việc của Knowledge Plane, không phải của bốn điểm đang xét. |
| Cloud sandbox do nhà cung cấp vận hành | Ngược với định vị self-hosted của AEGIS. |

---

## 7. Verify — kết quả thật

| Lệnh | Kỳ vọng | Kết quả |
|---|---|---|
| `go test -race -count=1 ./internal/...` | xanh, gồm test mới của I3 và I4 | ✅ exit 0, **15 gói** |
| `go test -race -count=1 ./tests/integration/...` | xanh | ✅ exit 0 |
| `node --test "node-daemon/test-fixtures/*_test.mjs"` | xanh, không hồi quy | ✅ **54/54 pass**, 0 fail |
| `node --test "tests/integration/*_test.mjs"` | xanh, gồm 3 file test mới | ✅ **67 pass, 0 fail**, 2 skip có sẵn |
| `make lint` | T9 + S1 xanh | ✅ `T9 OK` · `S1 OK` |
| `make healthcheck` | 2/2 | ✅ `all 2 checks passed` |
| `AEGIS_TEST_PG=... go test -run Postgres ./internal/budget/` | backend thật | ✅ **3/3 PASS**, gồm `TestPostgresRuntimeAccounting` |
| `db/migrations/run.sh` | thấy `0013` | ✅ applied, checksum `89cb9c15433b` |
| Cột + constraint trong DB thật | tồn tại và **có hiệu lực** | ✅ `runtime_ms`, `runtime_charge_cents`, `task_budget_runtime_nonneg`; `INSERT` giá trị âm **bị DB từ chối** |
| Daemon khởi động với module mới | import resolve, preflight OK | ✅ staging preflight OK (5 path), tunnel open, SIGTERM sạch |

**Test mới thêm:** **60 test** trên 6 file — 17 (I1, node) + 19 (I2, node) + 13 (I4, Go) + 11 (I3, Go, trong đó 1 test chạy trên Postgres thật).

**Rủi ro còn lại, nói thẳng:**

1. **Retry chưa được chạy thật với Docker hỏng.** Test phủ đầy đủ logic phân loại và vòng
   thử lại, và `watchChild` được test với tiến trình con thật, nhưng chưa ai rút phích Docker
   giữa một run thật. Đó là bài test tiếp theo nên làm.
2. **`ChargeRuntime` chưa nối vào vòng đời run.** Engine + schema + backend đã xong và có test,
   nhưng `TryCharge` vốn **chưa có caller production nào** trong repo, nên nối nó vào
   `run.finished` là một việc riêng, không thuộc phạm vi bốn điểm này.
3. **Scrub chỉ bảo vệ đường ra.** Prompt injection trong container vẫn đọc được credential
   *bên trong* sandbox. Xem §11.2.2 để biết giới hạn này được ghi nhận tường minh.
