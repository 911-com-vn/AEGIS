# AEGIS — Học hỏi từ Agent Orchestrator (Untrivial-ai)

> **Loại:** Nghiên cứu đối chiếu / field notes
> **Ngày:** 2026-09-12
> **Nguồn:** `github.com/Untrivial-ai/agent-orchestrator` @ `b705fde`, clone tại `~/AI/agent-orchestrator`
> **Phạm vi đọc:** tài liệu kiến trúc + source Go có chọn lọc (không đọc hết 401k dòng)

---

## 0. AO là gì, đo được

| | AO | AEGIS |
|---|---|---|
| Ngôn ngữ | Go 58% + TS 39% | Go + Node |
| Go production | **401.385 dòng**, 1.250 file, 581 file test | 17.439 dòng |
| Lưu trữ | SQLite (một file) | Postgres + NATS + Redis |
| Cách ly | **git worktree** — không container | worktree **+ container envelope** |
| Harness | **27** qua adapter | 5 qua bảng dữ liệu |
| Governance | **không có** | approval + audit + budget + capability |
| Đa tenant | không | có |

AO là **workspace desktop một người**; AEGIS là **control plane nhiều tenant**. Không cạnh tranh — nhưng AO đã giải xong vài bài toán mà AEGIS đang giải bằng cách khó hơn.

---

## 1. Kỹ thuật quan trọng nhất: hook thay vì đọc stdout

AO **không parse stdout** của agent. Nó cài hook vào config gốc của agent, và agent tự gọi ngược về AO khi có sự kiện.

`adapters/agent/claudecode/hooks.go` cài **10 hook** vào `.claude/settings.local.json`:

| Hook | Dùng để |
|---|---|
| `SessionStart` (matcher `startup|resume|clear|compact|fork`) | lấy native session id |
| `UserPromptSubmit` | → `active` |
| `PreToolUse` / `PostToolUse` / `PostToolUseFailure` | bộ ba để **tương quan** hộp thoại quyền với đúng tool đã bị chặn |
| `PermissionRequest` | → `blocked`, payload mang `tool_name` |
| `Stop` | → `idle` |
| `Notification`, `SubagentStop`, `SessionEnd` | tín hiệu bổ sung |

Ba chi tiết đáng học:

1. **Hook không được ghi gì ra stdout** — nếu ghi, nó vô tình trả lời hộp thoại quyền. AO ghi rõ điều này trong comment.
2. **Matcher `startup|resume|clear|compact|fork`** — chỉ `startup` là bỏ sót lần chạy `--resume`, nên native session id không được xác nhận. AO ghi kèm số issue (#4122) của lần bị lỗi.
3. **`LegacyCommandPrefixes`** — manager tự dọn hook do phiên bản cũ của chính nó cài, và **giữ nguyên hook do người dùng tự viết**.

### 1.1 AEGIS đã thiết kế đúng và chưa nối

Đây là phát hiện quan trọng nhất của lần đọc này. AEGIS **đã có sẵn gần hết**:

| Thành phần | Trạng thái |
|---|---|
| `node-daemon/interceptors/select.mjs` | `selectInterceptor('claude')` → `{ strategy: 'hook', can_inject: true }` |
| `docs/architecture/interceptor-matrix.md` | claude: hook ✓, wrapper **—** |
| `tests/integration/interceptor_matrix_test.mjs:115` | `assert.equal(selectInterceptor('claude').strategy, 'hook')` — **CI cưỡng chế** |
| `node-daemon/interceptors/hook.mjs` | `handleUserPromptSubmit`, `handleStop`, **`writeHooksFile()`** |
| `node-daemon/interceptors/hook_cli.mjs` | entry CLI cho hook |

Nhưng:

| Câu hỏi | Trả lời |
|---|---|
| `selectInterceptor` được gọi ở đâu? | **chỉ trong test** |
| `writeHooksFile` được gọi ở đâu? | **chỉ trong test** (`live_claude_hook_test.mjs`, lại còn gate `AEGIS_F7_LIVE=1`) |
| `daemon.mjs` có nhánh theo strategy không? | **không** — dùng thẳng `streamWrapperEvents` |

**Kết luận: với `claude`, chiến lược được tài liệu hoá VÀ được test cưỡng chế là `hook`, còn runtime thực tế chạy `wrapper`.**

`interceptor_matrix_test.mjs` kiểm bảng khớp tài liệu. **Không có gì kiểm daemon khớp bảng.** Đây đúng loại lỗi AEGIS đã gặp ở lượt trước (spec F9.1 nói có Inspector, code thì không) — nhưng lần này nó nằm ngay trong một hợp đồng có test.

Và AO chính là nửa còn thiếu: `hooksjson.Manager` — phần **cài đặt** hook. AEGIS có bộ nhận, có CLI, có bảng chiến lược, **thiếu bước ghi hook vào settings lúc staging**.
> ### ✅ ĐÃ SỬA (cùng ngày)
>
> Phát hiện trên đã được xử lý. Tóm tắt thay đổi:
>
> | Việc | Ở đâu |
> |---|---|
> | Tách **khả năng** khỏi **triển khai**: `planDispatch(engine)` | `node-daemon/interceptors/select.mjs` |
> | Daemon **thật sự hỏi bảng**, cảnh báo to khi rơi về wrapper | `node-daemon/daemon.mjs` |
> | Staging **cài hook** (merge, giữ hook người dùng, idempotent) | `claude_staging.mergeClaudeHooks` |
> | Staging **luôn ghi** `settings.json` (sửa lỗi Docker tạo thư mục) | `syncClaudeStaging` |
> | **Test ràng buộc bảng ↔ runtime** (11 test) | `tests/integration/dispatch_plan_test.mjs` |
> | Tài liệu nói rõ cái gì đã triển khai | `interceptor-matrix.md` + arch §11.5 |
>
> Ngoại lệ đáng chú ý so với đề xuất ban đầu: **`proxy` KHÔNG được bật.**
> `startProxy()` không có caller production, và `PROXY_URL` là `127.0.0.1` — trong
> container đó chính là container. Áp thẳng env của bảng sẽ **phá codex**. Nên
> `planDispatch` rơi về `wrapper` **và vứt env của chiến lược chưa triển khai**.
> Đây là chỗ đọc kỹ code đã cứu khỏi một thay đổi phá hoại.


---

## 2. Port tối thiểu + capability tuỳ chọn

`ports/agent.go` (536 dòng) định nghĩa `Agent` với **6 method bắt buộc** (`GetLaunchCommand`, `GetRestoreCommand`, `GetPromptDeliveryStrategy`, `GetAgentHooks`, `SessionInfo`, `GetConfigSpec`) và khoảng **20 interface capability tuỳ chọn**:

```go
type AgentAuthChecker interface{ AuthStatus(ctx) (AgentAuthStatus, error) }
type AgentBinaryResolver interface{ ResolveBinary(ctx) (string, error) }
type AgentNativeSessionTerminator interface{ TerminateNativeSession(ctx, SessionRef) error }
type BlockedActivitySignaler interface{ EmitsBlockedActivity() bool }
type ActiveTurnSteerer interface{ SteersActiveTurn() bool }
type EmptyComposerDetector interface{ ComposerIsEmpty(output string) bool }
type AgentInterfaceHandoff interface{ NativeConversationID(...) (string, bool, error) }
```

Harness nào làm được gì thì implement nấy. Đó là cách 27 harness cùng tồn tại mà không nổ tổ hợp.

**So với AEGIS:** `engine_matrix.mjs` là **một bảng có schema cố định** — thêm engine là phải điền đủ mọi trường. AO đảo lại: hợp đồng tối thiểu, phần còn lại là tuỳ chọn. Bảng của AEGIS chặt hơn ở chỗ ma trận wire-API (AO không cần vì không gọi provider), nhưng mở rộng thì AO dễ hơn nhiều.

---

## 3. Quy ước package cho mỗi harness

Mỗi adapter là một package ~2.500 dòng với **cùng bộ tên file**:

```
adapters/agent/claudecode/
  claudecode.go        # port Agent: launch / restore / session info
  activity.go          # suy ra activity state từ hook
  hooks.go             # cài hook vào config gốc của agent
  install.go           # resolve binary
  continuation.go      # resume phiên
  terminal_activity.go # suy ra activity từ output terminal
  terminal_surface.go
  *_test.go            # mỗi file một test
```

Phần dùng chung tách thành package riêng: `agentbase`, `activitystate`, `hookutil`, `hooksjson`, `terminalui`, `modelcatalog`, `binaryutil`, `authprobe`, `registry`.

Ví dụ `activitystate.StandardDeriveActivityState` — 37 dòng, chia sẻ cho các adapter có cùng bộ hook, kèm comment giải thích **vì sao `permission-request` map sang `waiting_input` chứ không phải `blocked`**: các adapter đó không cài bộ ba tool nên `blocked` sẽ không bao giờ được xoá trước khi lượt kết thúc.

---

## 4. Khám phá model, đừng hard-code

`AgentModelCatalog` + `AgentModelDiscoverer` + `AgentModelCatalogCache`: AO **hỏi chính CLI** xem nó có model nào, chuẩn hoá, cache qua restart, và dùng **`CatalogFingerprint`** — tóm tắt *mọi* đầu vào mà một lần khám phá sẽ đọc (binary + config) — để quyết định có cần khám phá lại không.

Có cả `ModelSelectionMode` (`catalog` / `text` / `mode`) và `CustomModelEntryMode` (`none` / `direct` / `configured`) vì các CLI khác nhau ở điểm này.

**Bài học trực tiếp cho AEGIS:** `engine_matrix.mjs` hard-code model id, và phiên này đã trả giá — `deepseek-v4.1-flash` bị HTTP 400 vì *tên sản phẩm ≠ model id*, và phải dò tay ra `deepseek-flash`.

---

## 5. Phân quyền đẩy xuống CLI, kèm bất biến bằng lời

`LaunchConfig` có `Permissions`, `AllowedTools`, `DisallowedTools`, và comment nói thẳng bất biến:

> *"They are the enforced read-only guarantee the reviewer relies on: bypassPermissions ignores both lists, so a restricted launch must leave Permissions off bypass."*

Đó là cách AO làm **reviewer chỉ-đọc**: ép ở tầng CLI của agent, không phải ở một proxy của nền tảng.

AEGIS làm ngược lại — kiểm soát ở tầng nền tảng (approval plane). Hai cách bổ sung nhau: AEGIS nên **thêm** allow/deny tool list cho các profile chỉ-đọc, vì nó rẻ, cưỡng chế được cả khi agent không đi qua gateway, và đúng cái AEGIS cần cho Profile A (§12).

---

## 6. An toàn khi can thiệp vào terminal của con người

Đây là phần AO suy nghĩ sâu nhất, và AEGIS **không có gì tương đương**.

`BlockedActivitySignaler` — vì sao chỉ được "nudge" bằng Enter khi harness vừa phát `blocked` **vừa** xoá được `blocked`:

> một Enter định gửi lại bản nháp **có thể thay vào đó trả lời hộp thoại quyền**.

`EmptyComposerDetector` — vì sao một fact `idle` cũ là chưa đủ:

> *"a stale activity=idle fact alone is insufficient because typing into a composer does not emit a lifecycle hook until the human submits it."*

Và `WaitingInputComposerReadiness`: composer rỗng **không** chứng minh được `waiting_input` với mọi harness — có harness render composer rỗng bên cạnh một ranh giới quyền.

AO còn ghi rõ một cách tiếp cận **đã bị revert** (PR #5): map thẳng không có luật ưu tiên thì hỏng khi có subagent chạy song song.

---

## 7. Kiểm tra binary trước khi dựng runtime

`ErrAgentBinaryNotFound` được trả về **trước khi** tạo runtime:

> *"so a missing CLI doesn't silently launch into an empty tmux pane that the reaper later mistakes for a live session."*

Cộng `AgentReadinessProvider` gộp các lần kiểm tra native, giữ snapshot trong bộ nhớ, có `InvalidateAgentInstallation` / `InvalidateAgentAuthentication` / `RecheckAgent`.

**AEGIS đã trả giá đúng lớp lỗi này**: `codex` có trên PATH nhưng luôn throw vì npm bỏ im lặng optional dep; `npx -y` bị `--read-only` nuốt. AEGIS có `verify-mcp-bins.sh` — nhưng nó là **bước CI**, không phải cổng preflight lúc dispatch như AO.

---

## 8. Những gì AEGIS đang hơn, giữ nguyên

1. **Container.** AO dựa vào máy người dùng đơn tenant. Envelope §11.2 của AEGIS mạnh hơn về bản chất.
2. **Governance.** Approval, audit ledger hash-chain, capability, ngân sách, delegation depth, lease — AO không có khái niệm nào.
3. **Ma trận wire-API.** AEGIS mô hình hoá `(engine wire-API) × (provider wire-API)`; AO không cần vì không gọi provider — nhưng cũng vì thế AO không giải được bài "Codex + MiniMax".
4. **Suy ra trạng thái.** AO có luật "không bao giờ lưu trạng thái hiển thị". AEGIS lưu `run_state.status`. Đây là **điểm AEGIS nên học**, không phải điểm hơn.

---

## 9. Đề xuất, theo thứ tự đáng làm

| # | Việc | Vì sao | Kích thước |
|---|---|---|---|
| 1 | **Nối `hook` cho claude** — gọi `selectInterceptor` trong `daemon.mjs`, gọi `writeHooksFile` trong `claude_staging.mjs` | Bảng + doc + test đã nói `hook`; runtime đang chạy `wrapper`. Nửa còn thiếu nhỏ, và AO chứng minh nó chạy được | **Nhỏ** |
| 2 | **Mở rộng bộ hook từ 2 lên ~8** — thêm `SessionStart`, `PreToolUse`/`PostToolUse`/`PostToolUseFailure`, `PermissionRequest`, `SessionEnd` | §5.2 đã có `run.tool.invoked {tool_name, args_digest}` và `approval.requested {command_hash, command_preview, risk}` — **đúng dữ liệu hook mang**. Envelope được thiết kế cho hook, đang được nuôi bằng scrape stdout | Vừa |
| 3 | **Thêm test kiểm daemon khớp bảng chiến lược**, không chỉ bảng khớp tài liệu | Bịt đúng lớp lỗi vừa phát hiện | **Nhỏ** |
| 4 | **Cổng preflight binary lúc dispatch**, không chỉ trong CI | Lớp lỗi đã gặp 2 lần (codex, npx) | Nhỏ |
| 5 | **Khám phá model từ CLI + fingerprint**, bỏ hard-code model id | `deepseek-v4.1-flash` → 400 | Vừa |
| 6 | **`AllowedTools`/`DisallowedTools` cho profile chỉ-đọc** | Cưỡng chế ở tầng CLI, bổ sung cho approval plane | Nhỏ |
| 7 | **Đổi capability engine sang interface tuỳ chọn** thay vì bảng schema cố định | Mở rộng engine dễ hơn; AO làm được 27 nhờ vậy | Lớn |
| 8 | **Thu "load-bearing rules" thành một trang + gate bằng test** | AO có 10 luật ngắn, cưỡng chế được. AEGIS rải bất biến khắp 29k dòng spec | Vừa |

---

## 10. Giới hạn của lần đọc này

- Đọc **tài liệu + source có chọn lọc**, không đọc hết 401k dòng Go. Các khẳng định về hành vi dựa trên comment và cấu trúc code, không phải chạy thử AO.
- Chưa đọc: `lifecycle/manager.go` (bộ giảm fact), `cdc/` (change data capture), `adapters/chatdriver/acp` (transport ACP), `session_manager/`. Đây là bốn chỗ còn nhiều thứ đáng học, đặc biệt **ACP** — vì nó là lối thoát khỏi lớp lỗi parse-stdout.
- Chưa kiểm chứng: liệu `hooksjson.Manager` có xử lý được `settings.json` mà AEGIS đang staging hay không (AEGIS stage `settings.json` + `claude.json`, AO ghi `.claude/settings.local.json`).

---

## 11. Phân tích cấu trúc bằng codegraph + gitnexus

Đã index cả hai repo bằng **hai công cụ độc lập** để đối chiếu chéo — số liệu chỉ đáng tin khi hai bộ đếm khác nhau đồng ý.

### 11.1 Quy mô

| | AEGIS | AO | tỉ lệ |
|---|---|---|---|
| File (GitNexus) | 360 | 3.206 | 8,9× |
| Node | 3.501 | 61.204 | 17,5× |
| Edge | 8.228 | 224.840 | 27,3× |
| **Edge / node** | **2,35** | **3,67** | **1,56×** |
| Community | 142 | 2.558 | 18× |
| Process | 111 | 300 | — |
| **Luồng sâu nhất** | **5 bước** | **8 bước** | — |
| **Chu trình import** | **0** | **5 (đều ở TypeScript)** | — |

| | AEGIS | AO |
|---|---|---|
| interface (codegraph) | 43 | **631** |
| route | 52 | 382 |
| struct | 141 | 2.963 |
| function | 777 | 15.041 |

Hai indexer độc lập cho cùng tỉ lệ file (~8,9×) và cùng thứ hạng, nên các số dưới đây đáng tin.

### 11.2 Bốn kết luận từ số liệu

**1. Kỷ luật kiến trúc của AEGIS không hề thua AO — đo được.**

| | AEGIS | AO |
|---|---|---|
| Chu trình import | **0** | 5, toàn bộ ở TS (electron main, renderer hooks, mobile) |
| Cohesion module tệ nhất | **0,565** (`Router`) | **0,163** (`Session_manager`) |

Backend Go của AO **sạch chu trình** — kỷ luật port/adapter của họ là thật. Nhưng module tệ nhất của họ tệ hơn module tệ nhất của AEGIS **3,5 lần**. Nghĩa là AEGIS không tụt về kiến trúc; AEGIS tụt về **khối lượng và độ hoàn thiện**.

**2. `Session_manager` cohesion 0,163 là con số đáng chú ý nhất trong cả hai repo.**

Mọi community khác của AO nằm trong 0,78–0,97. Riêng `session_manager` là 0,163 — **cách biệt 4–6 lần** so với mức tệ thứ nhì. Đối chiếu source thì khớp: `agent_switch_faults.go`, `agent_switching.go`, `agent_switching_chat.go`, `agentSwitchFlightRecorder`…

Bài học cho AEGIS: **chuyển harness giữa chừng (agent switching) là chỗ độ phức tạp nổ tung.** Nếu AEGIS định làm "đổi engine trong cùng một session", đây là bằng chứng định lượng rằng nó đắt hơn mọi thứ khác trong danh sách này. Đừng làm ngây thơ.

**3. AO dày và sâu hơn: 3,67 edge/node và luồng tới 8 bước, so với 2,35 và 5 bước.**

Phù hợp với những gì đọc được ở `ports/agent.go` — 6 method bắt buộc + ~20 interface tuỳ chọn sinh ra rất nhiều cạnh uỷ quyền. AEGIS phẳng hơn, một phần vì bảng engine là dữ liệu chứ không phải code.

**4. Luật chịu lực #8 của AO có đúng một ngoại lệ.**

> *"Adapters are leaves — Adapters never import core packages, only ports and domain"*

Truy vấn Cypher trên đồ thị import cho: **21 cặp production vi phạm, nhưng tất cả từ MỘT file** — `backend/internal/adapters/telemetry/localsqlite.go` kéo vào 21 file của `storage/sqlite/store/`. Cộng 7 cặp từ file `_test.go` (bình thường).

Nên phát biểu chính xác là: **luật đúng ở tầng kiến trúc, với đúng một ngoại lệ thực dụng** — một telemetry sink bản chất *chính là* một store. Không phải vi phạm hệ thống.

### 11.3 Cách chạy lại

```bash
cd ~/AI/agent-orchestrator
codegraph init -y .                 # 2.755 file → 55.770 node / 178.854 edge, 4,8 giây
gitnexus analyze . --skip-agents-md # 61.204 node / 224.840 edge / 2.558 community, 86 giây
```

`--skip-agents-md` để không sửa `AGENTS.md`/`CLAUDE.md` của repo đã clone.


> **✅ Mục 4 ĐÃ LÀM (cùng ngày).** `node-daemon/preflight.mjs` —
> `preflightDispatch(engine)` gate **trước khi spawn**:
>
> - host engine (agy/qodercli): kiểm binary trên PATH (`hostBinaryResolver`,
>   thuần, không spawn);
> - container engine (claude/codex): kiểm worker **image** tồn tại cục bộ
>   (`docker image inspect`) — kiểm sâu binary TRONG image vẫn ở CI
>   (`verify-mcp-bins.sh`), vì probe trong image mỗi dispatch tốn một `docker run`;
> - api engine (deepseek): không có gì để check.
>
> Fail-fast: dispatch bị từ chối bằng event `run.failed` có `preflight.checks`,
> daemon không spawn, log nêu rõ engine + binary/image thiếu. Có cờ
> `AEGIS_PREFLIGHT_DISABLED=1` để fail-open khi cần.
>
> Test: `tests/integration/preflight_test.mjs` (7) + ràng buộc daemon dùng nó trong
> `dispatch_plan_test.mjs`. Tất cả probe được inject — test không chạm Docker.


> **✅ Mục 8 ĐÃ LÀM (cùng ngày).** docs/architecture/load-bearing-rules.md — danh sách
> duy nhất 10 bất biến load-bearing của AEGIS, mỗi luật có cột Enforced by trỏ tới
> artifact cưỡng chế tồn tại thật. tests/integration/load_bearing_rules_test.mjs đọc
> chính tài liệu đó và fail nếu:
>
> - một luật thiếu Enforced by (tuyên bố mà không bảo vệ -> không có trong danh sách);
> - nơi cưỡng chế trỏ tới file không tồn tại (đúng lớp lỗi Inspector / matrix / preflight).
>
> Vì sao đắt giá: ba lỗi lặp trong một phiên đều là bất biến dàn trải trong văn xuôi —
> spec nói code có Inspector nhưng không có, matrix nói hook nhưng daemon chạy wrapper,
> preflight chỉ ở CI. Trang này + test gate là cách để những bất biến đó không thể rơi
> vào đúng khoảng trống "tài liệu nói X, code không có X" nữa.

> **✅ Mục 6 ĐÃ LÀM (cùng ngày).** node-daemon/tool_policy.mjs cưỡng chế
> AllowedTools/DisallowedTools vào tầng CLI cho profile hạn chế (readonly). Cờ CLI
> đã XÁC MINH chứ không suy đoán (chạy 2026-09-13): claude 2.1.270
> --disallowedTools/--allowedTools; codex exec 0.153.4 --sandbox read-only.
> Fail-closed: engine không có cơ chế xác minh (agy, qodercli, deepseek) thì bị TỪ
> CHỐI khi nằm dưới profile restricted — không bao giờ im lặng chạy không hạn chế
> (đúng invariant AO: bypassPermissions ignores both lists). Có R11 trong
> load-bearing-rules.md + test tests/integration/tool_policy_test.mjs (8 test).
> Operator override list tool qua env AEGIS_READONLY_DISALLOWED_TOOLS.

> **✅ Mục 5 ĐÃ LÀM (cùng ngày).** node-daemon/executors/deepseek_discovery.mjs
> khám phá model id từ provider (GET /models) thay vì hard-code tên model. Đã xác
> minh /models tồn tại và trả ["deepseek-flash","deepseek-v4-pro"]. DEEPSEEK_MODEL
> nếu set thì vẫn thắng nhưng được validate với catalog — tên marketing
> deepseek-v4.1-flash bị bắt bằng warning TRƯỚC run, không phải HTTP 400 giữa
> chừng. Discovery cache theo fingerprint (base,key), fail-open về fallback nếu
> network hỏng. Có R12 trong load-bearing-rules.md + tests/integration/
> deepseek_discovery_test.mjs (7 test).

> **Muc 7 DA LAM (cung ngay).** Khong chuyen sang module-interface kieu Go - do la
> cargo-cult voi 5 engine CLI chay bang config. Dung tinh than AO (capability hoi tren
> engine, khong o map trung tam): them capabilities.toolRestriction cho tung engine ngay
> trong engine_matrix.mjs + helper engineCapabilities(engine), GO map song song
> TOOL_CAPABILITY o tool_policy.mjs de no doc tu ma tran. Xem engine-provider-matrix.md §8.

> **Muc 1 mo rong (hook -> envelope) DA LAM (cung ngay).** Dong duy nhat con dang-do
> trong 11.5.2: hook events chay trong container da khong toi duoc envelope. Gio:
> hook ghi raw {name,payload} JSONL vao volume session (AEGIS_HOOK_EVENTS), daemon
> side host tail qua node-daemon/hook_events.mjs va map Stop->turn_event = chinh
> handleStop() roi fold vao envelope (cung duong turn_event cua wrapper). Loai duoc
> 2 duong kha di kia (NATS tu hook pha credential 11.2.2; doc stdout khong dang tin).
> De mo rong them PreToolUse/PostToolUse de tuong quan approval<->tool: chi them
> record(name,payload) o hook_cli + 1 nhanh map o handleHookEventLine.
