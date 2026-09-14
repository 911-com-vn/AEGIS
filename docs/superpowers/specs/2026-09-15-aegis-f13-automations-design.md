# F13 — Automations Design Spec (trigger định kỳ/sự kiện → dispatch)

> **Trạng thái:** Draft for review. Nguồn động lực: OpenHands chứng minh automations là sản phẩm đứng riêng (prebuilt automations, automation backend, TESTING_MATRIX riêng) — AEGIS có queue P0/P1/P2 nhưng chưa có khái niệm trigger. Plan triển khai viết riêng theo writing-plans sau khi spec được duyệt.

## 1. Định nghĩa

Automation = một trigger (cron | webhook | event-subscription) + một task template (workspace, prompt, engine, profile) → gateway dispatch run theo lịch/sự kiện, track kết quả chu kỳ.

## 2. Hợp đồng & lưu trữ

- Migration `0015_automations.sql` (up-only, R7): bảng `automations` — id (ULID), workspace_id, trigger_kind, trigger_spec (jsonb: cronexpr | secret path cho webhook | subject filter), task_template (jsonb), enabled, last_run_id, last_status, next_due_at, created_by, audit columns.
- Webhook trigger phải đi qua HMAC verifier sẵn có (`approval.WebhookVerifier` pattern) — không mở surface mới không auth (R1).
- Mỗi lần bắn trigger = idempotency key `(automation_id, trigger_occurrence_id)` — tái dùng idempotency store (24h Redis/in-memory).

## 3. Scheduler

- Cron tick: Asynq scheduled task `automation:tick` mỗi phút; gateway tick quét automations đến hạn → enqueue vào `DispatchTask` hiện có (điểm tắc duy nhất, fan-in 12). KHÔNG thêm đường enqueue thứ hai (R5-family: một nguồn sự thật).
- Event/webhook: handler → validate → enqueue cùng đường.
- Budget coupling: automation dùng budget của workspace (§10.4 cứng cho agent-triggered); run đắt hơn budget → `run.failed` như thường, không silent.
- Approval coupling: prompt của automation vẫn đi qua PolicyGate (R13) — automation KHÔNG bypass HITL; ask → pending approval như mọi run khác.

## 4. Console (dùng build:lib Task 8)
- Trang `/automations`: list + toggle enabled + last status; tạo/sửa để phase sau.

## 5. Ma trận hỏng (§21 style)
| Hỏng | Ứng xử |
|---|---|
| Tick trễ (queue nghẽn) | next_occurrence tính từ lịch, không cộng dồn — bỏ tick lỡ, không bù loạt |
| Dispatch fail | last_status=failed, giữ trigger; lỗi 3 lần liên tiếp → disable tự động + approval escalation on-call |
| Webhook trùng | idempotency key chặn ( occurrence id) |

## 6. Câu hỏi còn mở
1. Cron theo timezone nào (workspace-level setting?) 2. Giới hạn automation/tenant (default 20?) 3. Event-subscription sources giai đoạn đầu (chỉ NATS subjects nội bộ?).
