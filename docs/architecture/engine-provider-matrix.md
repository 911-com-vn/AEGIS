# AEGIS Engine × Provider Compatibility Matrix

> **Test-enforced artifact.** `tests/integration/engine_matrix_test.mjs` asserts
> that `node-daemon/executors/engine_matrix.mjs` agrees with the table below —
> engine ids, placement, provider and wire API must all match. Adding or
> changing an engine without updating **both** the module and this document
> fails CI. Same contract style as `interceptor-matrix.md`.
>
> **Nguồn:** bài học triển khai thực tế trong
> `aegis-container-agent-lessons.md` (§1 placement, §2 provider/wire-API).

---

## 1. Ma trận

`placement` — **container** = chạy trong worker image (dưới §11.2 envelope) ·
**host** = chạy trên máy node (chỉ có binary native) · **api** = daemon gọi HTTP API trực tiếp.

| engine | placement | provider | wire_api | provider_env |
|---|---|---|---|---|
| claude | container | anthropic-compatible | anthropic-messages | ANTHROPIC_API_KEY, ANTHROPIC_AUTH_TOKEN, ANTHROPIC_BASE_URL, ANTHROPIC_MODEL, CLAUDE_CODE_OAUTH_TOKEN |
| codex | container | openai | responses | OPENAI_API_KEY, CODEX_API_KEY, OPENAI_BASE_URL |
| agy | host | vendor-native | vendor-native | — |
| qodercli | host | qoder-account | vendor-native | — |
| deepseek | api | deepseek | openai-chat-completions | DEEPSEEK_API_KEY, DEEPSEEK_BASE_URL, DEEPSEEK_MODEL |
| acp | api | acp | acp | — |
| mock | api | mock | none | — |

## 2. Phiên làm việc (§15.3)

Mọi engine **phải** tiếp nối hội thoại qua các prompt liên tiếp trong cùng
`session_id`. Cờ resume khác nhau từng CLI:

| engine | Phiên mới | Tiếp nối |
|---|---|---|
| claude | `claude -p --continue <prompt>` | `claude -p --resume <id> <prompt>` |
| codex | `codex exec resume --last <prompt>` | `codex exec resume <id> <prompt>` |
| agy | `agy --continue -p <prompt>` | `agy --conversation <id> -p <prompt>` |
| qodercli | `qodercli -p --continue <prompt>` | `qodercli -p --resume <id> <prompt>` |
| deepseek | (hội thoại mới) | lịch sử lưu ở `agent_sessions/<session_id>.json` |
| acp | (protocol loadSession) | (JSON-RPC session — không CLI argv) |
| mock | (in-process) | (in-process - scripted events, không CLI) |

**Khi không nối lại được phiên.** CLI trong container giữ phiên ở thư mục home của
container nên phiên mất theo container; agy, qodercli và deepseek mất phiên khi run
chuyển sang node khác. Với run của factory, gateway đọc lại sự kiện của các run trước
cùng phiên từ JetStream và gửi kèm bản tóm lược (tối đa 24.000 ký tự, mỗi kết quả
công cụ giữ phần đầu và 400 ký tự cuối). Node chỉ đưa bản này cho agent khi phiên đã
mất, một lần mỗi run, và ghi `run.note` loại `session_replay`. Blind review không bao
giờ nhận.

**Hội thoại quá dài.** Các CLI tự nén. Với deepseek, node thay phần cũ bằng bản tóm
tắt khi hội thoại vượt khoảng 100.000 token, hoặc khi provider báo tràn ngữ cảnh (nén
rồi thử lại một lần). Lịch sử trong `<session_id>.json` giữ nguyên; bản tóm tắt nằm ở
`<session_id>.fold.json`.

## 3. Vì sao placement lại chia như vậy

| engine | Lý do |
|---|---|
| claude, codex | Có bản npm chạy Linux → cài được vào worker image, chạy dưới envelope §11.2 |
| agy, qodercli | **Chỉ có binary native macOS (Mach-O)** → không thể chạy trong image Linux (`node:22-bookworm-slim`). Package npm `agy` tồn tại nhưng **rỗng, không có binary** |
| deepseek | Không có CLI; gọi thẳng `/chat/completions` |

> **Quy tắc quyết định:** kiểm tra `file <binary>` **trước** khi thiết kế đường
> tích hợp. Có bản Linux ⇒ container. Chỉ có binary native ⇒ host CLI.
> Không có CLI ⇒ API.

## 4. Tương thích wire-API — chỗ dễ sai nhất

Engine **không** nói cùng giao thức với mọi provider. Ma trận dưới đây là
thứ phải kiểm tra **trước** khi nối một provider mới:

| | anthropic-messages | responses | openai-chat-completions |
|---|:---:|:---:|:---:|
| **claude** | ✅ trực tiếp | — | — |
| **codex** | — | ✅ trực tiếp | ❌ **cần proxy dịch** |
| **deepseek adapter** | — | — | ✅ trực tiếp |

**Ca thực tế đã gặp:**

- **Claude + MiniMax → chạy trực tiếp.** MiniMax có endpoint Anthropic-compatible
  (`https://api.minimax.io/anthropic`), nên chỉ cần `ANTHROPIC_BASE_URL` +
  `ANTHROPIC_AUTH_TOKEN`.
- **Codex + MiniMax → KHÔNG chạy được.** Codex CLI (từ 2026-02) đã **bỏ**
  `wire_api = "chat"`, chỉ nhận `"responses"`; MiniMax chỉ expose
  `/v1/chat/completions`. Muốn dùng phải có proxy dịch (LiteLLM/LM Studio).
- **DeepSeek:** model id công khai là `deepseek-flash` và `deepseek-v4-pro`
  — `deepseek-v4.1-flash` bị trả **400**. Tên sản phẩm ≠ model id.

## 5. Credential — forward cả họ, không hard-code một key

Daemon forward **toàn bộ** biến khớp `^(ANTHROPIC_|OPENAI_)` (và `DEEPSEEK_*`
cho engine api) vào container. Lý do: một triển khai có thể xác thực bằng
`ANTHROPIC_API_KEY` (Anthropic thật) **hoặc** `ANTHROPIC_AUTH_TOKEN` +
`ANTHROPIC_BASE_URL` (gateway tương thích). Chỉ forward một key sẽ **âm thầm**
mất cấu hình provider.

> Đọc cấu hình thật của agent trên máy dev (`~/.claude/settings.json`,
> `~/.codex/config.toml`) trước khi thiết kế đường truyền credential.

## 6. Cách verify khi thêm engine/provider

```bash
# 1. Binary có bản Linux không?  (quyết định container hay host)
file "$(which agy)"          # Mach-O 64-bit executable arm64  → host
file "$(which claude)"       # script/node                  → container được

# 2. Provider chấp nhận model id nào?
curl -s "$BASE/models" -H "Authorization: Bearer $KEY"
curl -s "$BASE/chat/completions" -H "Authorization: Bearer $KEY" \
  -H 'Content-Type: application/json' \
  -d '{"model":"<id>","messages":[{"role":"user","content":"hi"}],"max_tokens":5}'

# 3. Cờ resume thật của CLI
claude --help | grep -E 'continue|resume'
codex exec resume --help

# 4. Bin MCP có trong image không?  (bắt buộc nếu engine dùng MCP)
make verify-mcp-bins
```

## 7. Thêm engine mới — checklist

1. Thêm một entry vào `ENGINES` trong `node-daemon/executors/engine_matrix.mjs`.
2. Thêm **một dòng** vào bảng §1 và bảng §2 của tài liệu này.
3. Nếu `placement = container`: thêm package vào `docker/Dockerfile.aegis-worker`
   và vào `MCP_BINS` của `scripts/verify-mcp-bins.sh` nếu nó cung cấp MCP server.
4. Thêm option vào dropdown engine của `docs/architecture/aegis-e2e-console.html`.
5. `node --test tests/integration/engine_matrix_test.mjs` — phải xanh.

> Không cần sửa `coding_agent.mjs` hay `daemon.mjs`: cả hai đọc từ ma trận.

## 8. Capability - khai bao tren engine, khong tach bang (muc 7)

Moi engine khai bao capabilities.toolRestriction ngay trong ma tran, KHONG phai mot
map song song. Day la ban AEGIS cua "optional capability interfaces" ben AO: consumer
hoi engine no lam duoc gi (engineCapabilities(engine)), thay vi tu giu mot bang rieng.

| engine | capabilities.toolRestriction | CLI flag (da xac minh 2026-09-13) |
|---|---|---|
| claude | allow+deny | --disallowedTools / --allowedTools |
| codex | sandbox | --sandbox read-only |
| agy | none | - |
| qodercli | none | - |
| deepseek | none | - |

node-daemon/tool_policy.mjs doc capability tu ma tran, khong tu khai bao.

## 5. Auth probe (F-learnings Task 9)

**Test-enforced artifact:** tests/integration/auth_probe_test.mjs asserts every engine id in
engine_matrix.mjs has an entry in node-daemon/auth_probe.mjs AUTH_PROBES, and that the probe
commands below match the module. Adding an engine without its probe row fails CI.

A probe is a HINT, never a gate: unknown must not block dispatch (fail-closed stays with
the R8 preflight). Hard cap 10s per probe. Engines with no probe emit NO run.auth_probe
event at all (no noise). Learned from OpenHands src/api/acp-service:
claude prints JSON (read it, never the exit code), codex writes to stderr (merge streams, match
not-logged-in first), unknown means show-key-form - never guess.

| engine | probe | classify | notes |
|---|---|---|---|
| claude | claude auth status --json | JSON loggedIn boolean | exit code ignored on purpose |
| codex | codex login status | text, both streams merged | writes to stderr |
| agy | none | - | vendor account, no status command |
| qodercli | none | - | vendor account, no status command |
| deepseek | none | - | env-key driven, no CLI |
| acp | none | - | auth qua agentMethods (initialize); probe không áp dụng |
| mock | none | - | test engine |

## 9. Model & reasoning selectors (F17 §8.1)

Nguồn sự thật: `modelArgs`/`effortArgs` trong `node-daemon/executors/engine_matrix.mjs`
(`supportsModel(engine)`, `supportsEffort(engine)`, `modelArgs(engine, model)`,
`effortArgs(engine, level)`). Selector được chèn sau flag session và trước prompt;
khi dispatch không gửi `model`/`reasoning_level` thì argv giữ nguyên như cũ.

| engine | model selector | effort selector | supportsModel | supportsEffort |
|---|---|---|---|---|
| claude | `--model <id>` | `--effort <low|medium|high>` | ✅ | ✅ |
| codex | `-m <id>` | `-c model_reasoning_effort=<level>` | ✅ | ✅ |
| deepseek | request body field `model` (discovery R12, không phải CLI flag) | — | ✅ | — |
| agy | `--model <id>` (trước `-p`) | `--effort <low|medium|high>` (trước `-p`) | ✅ | ✅ |
| qodercli | — | — | — | — |
| acp | — | — | — | — |
| mock | — | — | — | — |

Engine không có selector đã verify mà dispatch vẫn yêu cầu `model`/`reasoning_level`
thì daemon fail-closed bằng `run.failed` — không âm thầm bỏ selector. Daemon truyền
selector theo từng run (`opts.model`/`opts.reasoningLevel`, env `AEGIS_MODEL`/
`AEGIS_REASONING_LEVEL` vào container, `opts.model` vào DeepSeek); **không** mutate
`process.env` vì nhiều run chạy đồng thời.

## 10. Tiered isolation + warm sandbox pool (W13)

| isolation | docker runtime args | node label cần có |
|---|---|---|
| container | (không thêm flag — `docker run` chuẩn) | — |
| gvisor | `--runtime=runsc` | `isolation:gvisor` |
| microvm | `--runtime=kata-runtime` (Kata/Firecracker) | `isolation:microvm` |

- Node khai báo label qua `AEGIS_RUNNER_LABELS` (vd `linux,docker,isolation:gvisor`);
  daemon gửi trong `identity` message của tunnel, gateway lưu `NodeStatus.Labels`.
- `DispatchHandler` gọi `PickNodeFor(ctx, labels)`: subset match (`RunnerLabels` +
  `isolation:<tier>` cho gvisor/microvm), chọn node active/nhẹ tải nhất; không khớp →
  `ErrNoMatchingNode` (Asynq retry, hết retry → `E_NO_MATCHING_NODE`), **không** gửi
  sang node khác. Unknown isolation → từ chối.
- Daemon kiểm lại label của chính node trước khi spawn; thiếu runtime → `run.failed`,
  không hạ cấp âm thầm về container thường.
- `AEGIS_SANDBOX_WARM_POOL_SIZE` mặc định `0` (tắt, giữ đường container cũ). Khi > 0,
  node pre-warm tối đa `min(N, 64)` sandbox (`--read-only` + image chuẩn); mỗi run
  claim một sandbox, chạy qua `docker exec`, rồi `docker rm -f` — sandbox không bao giờ
  được trả lại pool hay dùng cho run khác (chống cross-run state leak). Warm pool chỉ
  dùng cho tier `container`; gvisor/microvm luôn tạo container mới với runtime tương ứng.

## 11. External egress broker (W14)

Khi `DispatchTask.egress_broker = true` (`x-aegis.egressBroker.enabled`):

- `resolveContainerEnv` trong `container.mjs` trả **đúng hai** biến cho container:
  `AEGIS_BROKER_URL` + `AEGIS_WORKLOAD_TOKEN` (short-lived JWT per-run do gateway cấp).
  Không gọi `pickEngineEnv`, không forward API key thật vào sandbox.
- Broker nằm ngoài sandbox (Unix socket/loopback proxy), xác thực workload token, cưỡng
  chế `networkPolicy`/`mcpServers`/DLP rồi tự inject credential thật.
- Fail-closed: thiếu `AEGIS_BROKER_URL` (hoặc không phải `http(s)://`/`unix://`),
  thiếu workload token, hoặc engine không phải `container` placement (host CLI/API) →
  `run.failed`, không fallback sang key thật.
- Chưa có broker service trong repo: đây là seam env boundary + test chặn leak; token và
  URL không được log/scrub khỏi stdout (workload token nằm trong secret scrubber).

## 12. ACP flavors & presets (F17-Δ3, tham khảo `openbot-hub/openbot`)

Giữ `claude` (native `stream-json` + hooks) và `codex` (native CLI) ngoài ACP; mọi
CLI nói giao thức ACP chạy qua **một** runtime `node-daemon/executors/acp.mjs` kết
hợp bảng `ACP_FLAVORS` / `ACP_AGENT_PRESETS` trong
`node-daemon/executors/acp_flavors.mjs` (không thêm dòng vào §1 để giữ parity R6
với Go `ValidEngine`).

| preset | command | flavor | ghi chú |
|---|---|---|---|
| `claude_acp` | `claude-code-acp` | `claude_acp` | fallback khi chạy Claude qua ACP |
| `opencode` | `opencode acp` | `opencode` | `opencode/session/child_update`, `opencode/retry`, `todowrite` plan |
| `antigravity` | `agy acp` | `antigravity` | `sessionMeta.antigravity.disabledTools`, `update_steps` plan, `cancelLocallyThenResume` |
| `goose` | `goose acp` | `generic` | OpenBot preset |
| `qwen` | `qwen --acp` | `generic` | OpenBot preset |
| `omp` | `omp acp` | `generic` | OpenBot preset |
| `kiro` | `kiro-cli acp` | `generic` | OpenBot preset |

Bảo vệ tích hợp trong `acp.mjs`: JSON-RPC correlation theo `id` (bỏ `setTimeout`),
giới hạn dòng NDJSON `4 MiB`, fallback `session/load` → `session/new` khi
`sessionNotFound`, `requestPermission` fail-closed (chuẩn hóa thành
`run.question.asked` nếu ≥2 option `allow_once` và tool không ghi/sửa/xóa),
`_session/steering` khi `_meta.steering.supported === true`, stall watchdog theo
giai đoạn, loop breaker (5 lỗi tool liên tiếp / 8 bước lặp chu kỳ 3), chặn lỗi giả
`COMPLETED` (raw tool call text / empty answer), và `checkACPAgent` probe trước khi
quảng cáo engine.
