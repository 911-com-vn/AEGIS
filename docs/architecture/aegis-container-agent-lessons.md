# AEGIS — Bài học triển khai Coding Agent trong Docker

> **Loại:** Lessons learned / Field notes
> **Ngày:** 2026-09-10
> **Phạm vi:** Triển khai thực tế Coding Agent (Claude Code, Codex, AGY, QoderCLI, DeepSeek V4.1 Flash) qua Node Daemon + worker container — arch §11 (node-daemon/container), §15.3 (session continuity)
> **Bối cảnh đo:** macOS (Docker Desktop), gateway `:8443` + node daemon `node_local_01`, worker image `company/aegis-worker:v2.0`
> **Trạng thái:** Mọi vấn đề dưới đây đã được sửa **và verify bằng run thật**; commit tham chiếu ghi kèm từng mục.

---

## 0. Bảng tóm tắt

| # | Triệu chứng | Nguyên nhân gốc | Commit |
|---|---|---|---|
| 1 | Engine không chạy được trong container | Binary macOS (Mach-O) | `1be9be3` |
| 2 | Claude trong container mất provider | Chỉ forward `ANTHROPIC_API_KEY` | `0e71d03` |
| 3 | Codex không dùng được MiniMax | Codex chỉ nhận `wire_api=responses` | — (kết luận thiết kế) |
| 4 | Model id bị API trả 400 | Tên sản phẩm ≠ model id | `2b751d5` |
| 5 | Container không thấy skills/MCP của host | Config host không được mount | `0e71d03` |
| 6 | MCP gitnexus lỗi `ENOENT` | Đường dẫn host tuyệt đối | `0e71d03` |
| 7 | Package `codegraph` cài xong không có bin | npm package rỗng | `7180863` |
| 8 | Postgres MCP "Connected" nhưng agent không có tool | `npx` dưới `--read-only` | `6db3ad3` |
| 9 | Sửa code daemon không có tác dụng | Image "nướng" sẵn code | `c8f89c6` |
| 10 | Agent soi chính source của AEGIS | `spawn` thiếu `cwd` | `c8f89c6` |
| 11 | Workspace rỗng | Mount source không tồn tại | `c8f89c6` |
| 12 | SSE im lặng, run "treo" | NATS consumer thoát khi lỗi tạm thời | `5e4a43f` |
| 13 | MCP mới thêm trên Mac không được nhận | Staging chỉ sync lúc daemon start | `f8c7a66` |
| 14 | 69 container rác | Thiếu `--rm` | `f8c7a66` (vận hành) |
| 15 | `codex` có trên PATH nhưng luôn throw | npm **âm thầm bỏ qua** aliased optional dep | `2f8aa47` |
| 16 | Core code chứa connection string của tổ chức | Cấu hình nhúng thay vì do deployment cấp | `54e6cbd` |

---

## 1. Chọn nơi chạy engine: host hay container

### 1.1 Binary macOS không chạy được trong image Linux

**Triệu chứng.** `agy` và `qodercli` không thể cài vào worker image.

**Nguyên nhân gốc.** Cả hai là **Mach-O 64-bit arm64** — binary native macOS (AGY ~181MB). Image nền là `node:22-bookworm-slim` (Linux). Package npm `agy` tồn tại nhưng **rỗng (0.0.0), không có binary**.

**Cách sửa.** Tách theo khả năng cài đặt:

| Engine | Nơi chạy | Lý do |
|---|---|---|
| `claude`, `codex` | **Container** | Có bản npm chạy Linux |
| `agy`, `qodercli` | **Host CLI** | Chỉ có binary macOS |
| `deepseek` | **API trực tiếp** (từ daemon) | Không cần CLI |

Daemon **không** phân luồng bằng một danh sách hard-code. Placement là một trường
trong bảng chuẩn `node-daemon/executors/engine_matrix.mjs`, và daemon hỏi bảng đó:

```js
import { runsInContainer } from './executors/engine_matrix.mjs';

if (!runsInContainer(engine)) { runCodingAgent(...); }   // host CLI
else { /* spawn worker container */ }
```

> Ban đầu chỗ này là `const IN_IMAGE = ['claude', 'codex']`. Nó đã bị bỏ: thêm một
> engine phải sửa hai nơi (bảng + switch), và `tests/integration/engine_matrix_test.mjs`
> không thể đối chiếu một hằng số nằm rải rác. Placement giờ là dữ liệu, không phải code.

**Bài học.**
- Kiểm tra `file <binary>` **trước khi** thiết kế đường tích hợp. Đừng giả định CLI nào cũng có bản Linux.
- Kiến trúc phải cho phép **cả hai** đường chạy engine; đừng ép mọi thứ vào container.
- Ghi rõ lý do trong comment code — nếu không, người sau sẽ "sửa" bằng cách thêm lại vào image và làm hỏng build.

### 1.2 Session continuity (§15.3) phải đúng cho CẢ HAI đường

**Bài học.** "Chạy được" chưa đủ; mỗi engine phải **tiếp nối hội thoại** qua các prompt liên tiếp. Cờ resume khác nhau từng CLI:

| Engine | Phiên mới | Tiếp nối |
|---|---|---|
| claude | `-p --continue` | `-p --resume <id>` |
| codex | `exec resume --last` | `exec resume <id>` |
| agy | `--continue -p` | `--conversation <id> -p` |
| qodercli | `-p --continue` | `-p --resume <id>` |
| deepseek | (mặc định) | lưu history vào `agent_sessions` |

**Bài học.** Có **test riêng** cho `buildCodingAgentCommand` (`coding_agent_test.mjs`) — đây là loại lỗi rất dễ tái phát khi thêm engine.

---

## 2. Credential & provider

### 2.1 "API key" không phải lúc nào cũng là API key

**Triệu chứng.** Claude trong container chạy nhưng không gọi được model.

**Nguyên nhân gốc.** Trên máy này Claude Code **không dùng Anthropic trực tiếp** mà qua **MiniMax** (Anthropic-compatible):

```json
{ "env": {
  "ANTHROPIC_BASE_URL": "https://api.minimax.io/anthropic",
  "ANTHROPIC_AUTH_TOKEN": "sk-cp-…",
  "ANTHROPIC_MODEL": "MiniMax-M3[1m]"
}}
```

Daemon chỉ forward `ANTHROPIC_API_KEY` → **mất toàn bộ cấu hình provider**.

**Cách sửa.** Forward **cả họ** biến môi trường, không hard-code từng key:

```js
function pickEnv(re) {                       // re = /^(ANTHROPIC_|OPENAI_)/
  const out = {};
  for (const [k, v] of Object.entries(process.env)) if (re.test(k) && v) out[k] = v;
  return out;
}
```

**Bài học.** Đừng giả định tên biến credential. **Đọc cấu hình thật của agent trên máy dev** (`~/.claude/settings.json`, `~/.codex/config.toml`) trước khi thiết kế đường truyền.

### 2.2 Wire-API compatibility phải kiểm tra TRƯỚC khi nối

**Phát hiện.** Codex CLI (từ 2026-02) **đã bỏ `wire_api = "chat"`**, chỉ nhận `"responses"`:

```
Error loading config.toml: `wire_api = "chat"` is no longer supported.
```

MiniMax chỉ expose `/v1/chat/completions` (**không có** Responses API). Claude Code thì chạy trực tiếp được vì MiniMax có endpoint Anthropic-compatible (`/anthropic`).

**Bài học.**
- Ma trận tương thích phải là: **(engine wire-API) × (provider wire-API)**. Lệch nhau thì cần proxy dịch (LiteLLM) — chi phí vận hành đáng kể, phải quyết định trước.
- Đây là loại lỗi **chỉ lộ ra khi chạy thật**, không lộ khi đọc docs.

### 2.3 Model id ≠ tên sản phẩm

**Triệu chứng.** `deepseek-v4.1-flash` → HTTP 400 từ DeepSeek.

**Nguyên nhân gốc.** API chỉ chấp nhận `deepseek-flash` và `deepseek-v4-pro`:

```
The supported API model names are deepseek-flash, deepseek-v4-pro
```

**Bài học.** Luôn **probe API thật** trước khi cấu hình:

```bash
curl -s https://api.deepseek.com/models -H "Authorization: Bearer $KEY"
curl -s https://api.deepseek.com/chat/completions -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"deepseek-flash","messages":[{"role":"user","content":"hi"}],"max_tokens":5}'
```

Đừng lấy model id từ tên marketing hay bài báo.

---

## 3. Kế thừa cấu hình host vào container

### 3.1 Agent trong container là môi trường SẠCH

**Triệu chứng.** Claude trong container có ~30 skills nhưng **không có MCP nào**.

**Nguyên nhân gốc.** Container chỉ mount workspace + sessions; **không mount** `~/.claude`.

**Cách sửa.** Mount read-only:

```
-v ~/.claude:/home/agent/.claude:ro                          # skills, plugins, hooks, settings.json
-v <staging>/claude.json:/home/agent/.claude.json:ro         # MCP servers
-v <staging>/settings.json:/home/agent/.claude/settings.json:ro
```

### 3.2 File config 0600 → phải có bản staging

**Nguyên nhân gốc.** `~/.claude.json` là `-rw-------` (600, chỉ user host). Container chạy uid **10001** → không đọc được.

**Cách sửa.** Copy sang staging với mode **0644** (dir staging để world-readable).

**Bài học.** Kiểm tra **quyền file**, không chỉ sự tồn tại. Mount thành công ≠ đọc được.

### 3.3 Đường dẫn MCP tuyệt đối của host không tồn tại trong container

**Triệu chứng.**

```
gitnexus: /opt/homebrew/bin/gitnexus mcp - ✘ ENOENT: posix_spawn '/opt/homebrew/bin/gitnexus'
```

**Cách sửa.** Viết lại command về **tên trên PATH** khi tạo staging:

```js
if (next.command.startsWith('/')) next.command = next.command.split('/').pop();
// /opt/homebrew/bin/gitnexus  ->  gitnexus  (/usr/local/bin/gitnexus trong image)
```

**Bài học.** Mọi thứ "trỏ ra ngoài" (command, script path, hook) đều phải được **dịch địa chỉ** khi đi từ host vào container.

### 3.4 MCP server phải cài trong image — và package phải THẬT

**Triệu chứng.** `npm install -g codegraph` cài xong nhưng `codegraph: not found`.

**Nguyên nhân gốc.** npm package **`codegraph@1.0.0` là package rỗng** — chỉ có `package.json`, không `bin`, không `dist`. CodeGraph thật là **`@colbymchenry/codegraph`** (có `bin: { codegraph: 'npm-shim.js' }`), kèm optionalDependency platform bundle `@colbymchenry/codegraph-linux-x64`.

**Bài học.** Sau khi `npm install -g`, **luôn verify bin tồn tại**:

```bash
docker run --rm --entrypoint sh company/aegis-worker:v2.0 -c 'which gitnexus codegraph; gitnexus --version'
```

Đừng tin tên package trên npm trùng với tên sản phẩm.

### 3.4b. npm âm thầm bỏ qua aliased optional dependency

**Triệu chứng.** `codex` **có** trên PATH nhưng mọi lệnh đều throw:

```
Error: Missing optional dependency @openai/codex-linux-arm64.
Reinstall Codex: npm install -g @openai/codex@latest
```

**Nguyên nhân gốc.** `@openai/codex` phát hành binary nền tảng dưới dạng
**aliased optional dependency**:

```json
"optionalDependencies": {
  "@openai/codex-linux-arm64": "npm:@openai/codex@0.154.0-linux-arm64"
}
```

Khi cài codex **cùng một lệnh npm** với bộ MCP package, npm **bỏ qua** optional
dep này (đúng như thiết kế của npm: optional dep không cài được thì coi là
thành công). Trên image sạch, cài **một mình** codex thì lại **hoạt động** —
đó là bằng chứng cô lập được nguyên nhân.

**Cách sửa.** Tách layer: CLI agent cài riêng, MCP package cài riêng
(`2f8aa47`).

**Bài học.**
- `npm install -g` **thành công ≠ binary chạy được**. Luôn verify bằng cách
  **chạy** binary, không chỉ `which`.
- Optional dependency + alias là tổ hợp dễ bị bỏ qua nhất — nghi ngờ nó trước.
- Đây chính là ca mà **cổng CI `verify-mcp-bins` bắt được ngay lần chạy đầu**
  (§7) — bằng chứng rằng cổng đó đáng tồn tại.

### 3.5 Staging phải đồng bộ MỖI LẦN dispatch

**Triệu chứng.** Thêm MCP trên Mac nhưng run tiếp theo vẫn không thấy.

**Nguyên nhân gốc.** Staging chỉ được tạo **một lần khi daemon start**.

**Cách sửa.** `claude_staging.mjs` + gọi `syncClaudeStaging()` **trước mỗi lần spawn container** (`f8c7a66`).

**Bài học.** Với cấu hình có nguồn ở ngoài (host), **đồng bộ tại thời điểm dùng**, không phải tại thời điểm khởi động.

### 3.6. Core code không được biết về tổ chức cụ thể nào

**Triệu chứng.** `make lint` (T9) fail: `node-daemon/claude_staging.mjs` chứa
token bị cấm và connection string của một database cụ thể.

**Nguyên nhân gốc.** Bản năng "làm cho nó chạy" dẫn tới nhúng thẳng MCP server
của deployment vào module core.

**Cách sửa.** Đưa cấu hình ra **deployment**: `AEGIS_CONTAINER_MCP` (JSON inline)
hoặc `AEGIS_CONTAINER_MCP_FILE` (đường dẫn file). Core code chỉ định nghĩa **cơ
chế**, không định nghĩa **giá trị** (`54e6cbd`).

**Bài học.** Khi cần một giá trị đặc thù của tổ chức, đó là tín hiệu phải thêm
**điểm cấu hình**, không phải thêm hằng số. Lint T9 tồn tại đúng vì lý do này —
hãy chạy `make lint` **trước khi** commit, đừng đợi CI.

---

## 4. Bẫy runtime trong container

### 4.1 `npx` dưới `--read-only` là một cái bẫy

**Triệu chứng.** Postgres MCP được cấu hình, `claude mcp list` báo **✔ Connected**, nhưng agent **không có tool** `mcp__postgres__*`.

**Nguyên nhân gốc.** Command là `npx -y @modelcontextprotocol/server-postgres`. `npx` **resolve/tải package từ registry trước**; dưới rootfs `--read-only` việc này **vượt quá cửa sổ khởi động MCP của Claude Code** → server bị **âm thầm bỏ qua** cho run đó.

**Cách sửa.** Gọi **bin đã cài sẵn trong image**:

```diff
- command: 'npx', args: ['-y', '@modelcontextprotocol/server-postgres', '<conn>']
+ command: 'mcp-server-postgres', args: ['<conn>']
```

**Bài học.**
- Trong container `--read-only`, **không dùng `npx`/`npm exec`** cho thứ gì chạy lúc khởi động.
- Lỗi này **im lặng** — không có exception, chỉ thiếu tool.

### 4.2 `claude mcp list` KHÔNG phải bằng chứng

**Bài học quan trọng nhất về verify.** `claude mcp list` là **lệnh quản trị** (đọc config + health-check). Nó báo "Connected" trong khi run thật **không expose tool**.

**Ground truth** = tool prefix mà agent thực sự có trong một run. Ba lớp verify:

| Lớp | Lệnh | Chứng minh được |
|---|---|---|
| 1. Config | `cat /home/agent/.claude.json` | File có mặt, đúng nội dung |
| 2. Connect | `claude mcp list` | Server spawn + handshake được |
| 3. **Expose** | chạy agent hỏi "liệt kê MCP tool prefix" | **Tool thực sự dùng được** |

Chỉ lớp 3 mới là bằng chứng.

### 4.3 Image "nướng" sẵn code daemon

**Triệu chứng.** Sửa `agent-run.mjs` trên host, restart daemon, nhưng hành vi **không đổi**.

**Nguyên nhân gốc.** Dockerfile có `COPY node-daemon/ /app` **lúc build**. Container chạy bản trong image, không phải bản trên host.

**Bài học.** Sửa bất cứ gì dưới `node-daemon/` → **phải rebuild image**. Ghi rõ điều này ở đầu Dockerfile để người sau không mất thời gian.

### 4.4 Thứ tự layer Dockerfile quyết định tốc độ vòng lặp dev

**Trước.** `npm install -g` (layer nặng ~7 phút) nằm **sau** `COPY code` → mỗi lần sửa 1 dòng code phải cài lại toàn bộ npm.

**Sau.** Đảo thứ tự: layer nặng **trước**, `COPY code` **sau** → sửa code rebuild **vài giây**.

**Bài học.** Trong Dockerfile, **luôn xếp layer theo tần suất thay đổi tăng dần**: hệ thống → dependency → code.

### 4.5 `spawn` không có `cwd` → agent chạy trong WORKDIR của image

**Triệu chứng.** Claude báo: *"Codebase này không phải super_app… Tên dự án: `aegis-node-daemon`"*.

**Nguyên nhân gốc.** `agent-run.mjs` gọi `spawn(command, args)` **không set `cwd`** → thừa hưởng `WORKDIR /app` của image — mà `/app` **chính là source code của AEGIS node-daemon** (do `COPY node-daemon/ /app`).

**Cách sửa.**

```js
const workdir = resolveWorkdir();            // AEGIS_WORKDIR, mặc định /app/workspaces
const child = spawn(command, args, { cwd: workdir, ... });
```

Có fallback về WORKDIR khi mount vắng mặt (thoái hoá an toàn thay vì crash).

**Bài học.** Trong image có sẵn code của chính hệ thống, **WORKDIR mặc định là một cái bẫy im lặng**. Agent sẽ "trả lời rất tự tin" về sai codebase.

### 4.6 Mount source không tồn tại → Docker tạo thư mục RỖNG

**Triệu chứng.** Agent có workspace nhưng trống.

**Nguyên nhân gốc.** Mặc định `--workspace-mount /var/data/workspaces:/app/workspaces`, nhưng **`/var/data/workspaces` không tồn tại trên macOS**. Docker **âm thầm tạo** thư mục rỗng (root-owned) và mount nó.

**Cách sửa.** Nguồn workspace = `--workspace-mount` > `$AEGIS_WORKSPACE_SRC` > **cwd của daemon** (`c8f89c6`).

**Bài học.** Đường dẫn kiểu Linux (`/var/data/...`) **không tồn tại trên macOS**. Và bind-mount **không báo lỗi** khi source thiếu — hãy validate source trước khi spawn.

---

## 5. Control plane

### 5.1 Consumer NATS không được thoát khi gặp lỗi tạm thời

**Triệu chứng.** Console "treo" ở bước Container: dispatch thành công, daemon emit đủ event (`seq=43`), nhưng SSE **im lặng**.

**Nguyên nhân gốc (2 lớp).**
1. Gateway cấu hình sai Redis (dùng `6379` cần auth thay vì `6380`) → `NOAUTH`. Biến đúng là **`AEGIS_REDIS_ADDR`**, không phải `REDIS_URL`.
2. `PullMaxWaiting(1)` → lỗi `Exceeded MaxWaiting`; và `consumeJetStream` **`return`** khi gặp lỗi fetch không-timeout → **thoát vòng lặp vĩnh viễn**, ngừng consume.

**Cách sửa.** `PullMaxWaiting(100)` + **không thoát**: log rồi `continue` (`5e4a43f`).

**Bài học.** Vòng lặp consume **không bao giờ được `return`** vì lỗi vận chuyển tạm thời. Lỗi phải **thoái hoá có kiểm soát** (retry + log), không được biến thành "chết im lặng".

### 5.2 Đường dẫn config có thể bị launcher patch override

**Triệu chứng (ngoài AEGIS, cùng bản chất).** Sửa `~/.dsh/settings.yaml` nhưng không có tác dụng.

**Nguyên nhân gốc.** Tiến trình chạy với `--patch ollama.cordis.yml`, patch này **override đường dẫn** settings document sang chỗ khác.

**Bài học.** Khi config "không có tác dụng", **tìm document ĐANG hoạt động** thay vì giả định đường dẫn mặc định. Kiểm tra: process args (`--patch`, `-c`), env, và cả lớp override của launcher.

---

## 6. Vệ sinh hạ tầng

### 6.1 Container one-shot phải luôn `--rm`

**Triệu chứng.** Tồn đọng **69 container** `aegis-run_*` (image v1.0, chạy tới 20 giờ).

**Nguyên nhân gốc.** Cơ chế cũ dùng `docker run -d` **không có cleanup**.

**Cách sửa.** Cơ chế hiện tại dùng foreground + `--rm`. Dọn 69 container cũ + `docker builder prune -f` (**thu hồi ~6 GB**).

**Bài học.** Mọi run one-shot phải `--rm`. Định kỳ `docker system df` để phát hiện rò rỉ.

### 6.2 Phân biệt tài nguyên của dự án và của dự án khác

**Bài học.** Khi dọn dẹp, **lọc theo tên/image của mình** (`--filter name=aegis-run_`) và **liệt kê trước khi xoá**. Trên máy dev thường có container của nhiều dự án (keycloak, superapp, tdai…) — không được xoá bừa.

---

## 7. Kỷ luật verify

1. **Ground truth là hành vi thật.** Lệnh quản trị có thể báo "OK" trong khi tính năng không hoạt động (mục 4.2).
2. **Tái hiện đúng đường production.** Khi debug, chạy container với **đúng** mount/env/flags như daemon build — không dùng lệnh `docker run` "gần giống". Nhiều lỗi chỉ xuất hiện dưới `--read-only`, `--user 10001`, hoặc network bridge.
3. **Verify bằng artifact, không bằng suy luận.** Ví dụ: đọc event thật từ NATS/SSE để xem agent trả lời gì, thay vì suy ra từ config.
4. **Đọc lại code path thật** khi một thay đổi "không có tác dụng" — thường là do đang sửa **bản sao** (host vs image, file này vs file được mount).

---

## 8. Checklist khi thêm engine / provider mới

**Trước khi viết code:**

- [ ] Binary/package có bản **Linux** không? (`file <bin>`) → quyết định container hay host CLI
- [ ] Wire-API của engine có khớp provider không? (chat-completions vs responses vs anthropic)
- [ ] **Model id thật** là gì? → probe `/models` + một completion thật
- [ ] Credential thật nằm ở đâu, tên biến gì? → đọc config của agent trên máy dev
- [ ] Cờ **session continuity** của CLI là gì? (`--continue`/`--resume`/`--conversation`)

**Sau khi thêm:**

- [ ] Thêm case vào `buildCodingAgentCommand` + test trong `coding_agent_test.mjs`
- [ ] Nếu cài vào image: **verify bin tồn tại** trong image
- [ ] Nếu có MCP: chạy **lớp verify 3** (agent liệt kê tool prefix thật)
- [ ] Nếu sửa `node-daemon/`: **rebuild image**, không chỉ restart daemon
- [ ] Thêm engine vào dropdown console (`aegis-e2e-console.html`)

---

## 9. Hệ quả thiết kế (đề xuất cập nhật arch)

1. **§11.2 — hợp đồng mount của worker container** nên được ghi thành danh sách chuẩn (workspace, sessions, agent config) kèm **quy tắc quyền** và **quy tắc dịch đường dẫn**, thay vì để từng triển khai tự nghĩ.
2. **§15.3 — nên định nghĩa rõ "đơn vị thực thi"**: một run = một container one-shot + một process agent; "restart agent" là khái niệm **không tồn tại**; continuity đến từ volume + cờ resume.
3. **Cần một bước "staging/sync" chính thức** cho cấu hình agent (host → container), chạy **mỗi dispatch**, có log quan sát được.
4. **Ma trận tương thích engine × provider × wire-API** nên là một artifact của repo (tương tự `interceptor-matrix.md`), để không phải phát hiện lại bằng lỗi runtime.
5. **Danh mục MCP server của image** nên được verify tự động trong CI (bin tồn tại + `--version` chạy được), vì lỗi loại này chỉ lộ khi chạy thật.
6. **Health-check của node nên bao gồm** "staging config đọc được bởi uid 10001" — đúng loại lỗi đã gặp ở mục 3.2.

---

## 10. Phụ lục — công thức gỡ lỗi nhanh

```bash
# 1. Agent trong container thấy gì?
docker run --rm --user 10001:10001 \
  -v ~/.claude:/home/agent/.claude:ro \
  -v /tmp/aegis-claude/claude.json:/home/agent/.claude.json:ro \
  -v /tmp/aegis-claude/settings.json:/home/agent/.claude/settings.json:ro \
  --entrypoint sh company/aegis-worker:v2.0 -c 'claude mcp list'

# 2. Agent CHẠY Ở ĐÂU? (kiểm tra cwd — mục 4.5)
docker run --rm --entrypoint sh company/aegis-worker:v2.0 -c 'pwd'

# 3. Image có code mới chưa? (mục 4.3)
docker run --rm --entrypoint sh company/aegis-worker:v2.0 -c 'grep -c resolveWorkdir /app/agent-run.mjs'

# 4. Bin MCP có trong image không? (mục 3.4)
docker run --rm --entrypoint sh company/aegis-worker:v2.0 -c 'which gitnexus codegraph mcp-server-postgres'

# 5. Event thật mà daemon publish (ground truth)
#    subscribe 'aegis.v1.<ws>.run.<node>.<run>.>' TRƯỚC khi dispatch

# 6. Staging có tươi không?
stat -f '%Sm %N' /tmp/aegis-claude/*.json
```
