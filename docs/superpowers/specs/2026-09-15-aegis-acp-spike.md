# Spike: ACP (Agent Client Protocol) làm wire strategy cho AEGIS

> **Trạng thái: DRAFT — probe script đã sẵn sàng (`scripts/spikes/acp_probe.mjs`), live handshake CHƯA chạy trong session này.** Kết luận kiến trúc chỉ chốt sau khi chạy probe với >= 1 ACP agent thật.

## Mục tiêu

Hai lần đọc liên tiếp (agent-orchestrator learnings §10 + OpenHands learnings §2) đều chỉ về ACP như lối thoát khỏi lớp lỗi parse-stdout/hook-fragile. OpenHands đã chạy production-beta với claude/codex/gemini qua ACP. Câu hỏi spike: wire strategy `acp` trong `engine_matrix.mjs` (một lần làm thay N integration) có thay thế/đi trước các integration per-engine của AEGIS được không?

## Phương pháp

1. `ACP_AGENT_CMD='claude --acp' node scripts/spikes/acp_probe.mjs` (zero-dependency JSON-RPC stdio driver, 10s window, ghi mọi banner/JSON trả về).
2. Lặp cho codex/gemini nếu CLI hỗ trợ ACP mode.
3. Đối chiếu 3 event kinds (message/delta/tool-call) với envelope AEGIS (`run.*` types) và session resume (ACP session id ↔ §15.3).

## Tiêu chí quyết định (điền sau live run)

| Câu hỏi | Kết quả |
|---|---|
| Agent nào trả lời `initialize` đúng JSON-RPC? | TBD |
| Delta/tool-call event map 1:1 sang `run.output.delta` / `run.tool.invoked`? | TBD |
| Session resume qua ACP có thay thế `--resume <id>` per-engine không? | TBD |
| Placement: ACP agent chạy trong worker image (container) hay host? | TBD |

## Caveat đã học từ OpenHands

- OpenHands pin `agent-client-protocol` dưới 0.11 vì **0.11 phá SDK của họ** — ACP vẫn tiền-1.0, breaking change là chuyện đã xảy ra. Spike PHẢI ghi protocolVersion agent trả về; production task phải pin version + test tương thích từ đầu.
- Đừng bỏ engine matrix hiện tại cho tới khi ACP chứng minh map được CẢ session resume lẫn approval/cancel semantics (interceptor `cancel` capability hiện chỉ codex/qodercli/opencode/agy có).

## Next

Sau live run: điền bảng tiêu chí + quyết định production task (engine `acp` row + interceptor capability row + test) theo đúng quy trình matrix (R6).
