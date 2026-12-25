# Thiết kế: webhook quyết định phê duyệt từ bên ngoài (F5-Δ1)

**Ngày:** 2026-12-26 · **Trạng thái:** đã duyệt và cài đặt (2026-12-26) · **Liên quan:** H7 trong
[kế hoạch đợt 3](../plans/2026-12-26-aegis-factory-wave3.md)

## 1. Hiện trạng

`POST /api/v1/webhooks/approvals` chưa bao giờ hoạt động:

| Vấn đề | Hậu quả nếu chỉ sửa lỗi 401 |
|---|---|
| Đăng ký sau nhóm bearer nên luôn trả 401 | |
| `WebhookDispatch` không được nối | Trả `202 accepted` rồi bỏ quyết định |
| Thiếu `AEGIS_WEBHOOK_SECRET` thì dùng khóa viết sẵn trong mã nguồn | Ai đọc mã cũng ký được |
| Gửi đi và nhận về dùng chung khóa, cùng định dạng chữ ký | Ai nhận thông báo có thể gửi ngược nó vào |
| Chỉ lấy một khóa (ngẫu nhiên) trong các workspace | Khóa của workspace này áp dụng cho workspace khác |
| Không có thời gian trong chữ ký | Gửi lại được mãi |

Ngoài ra, cổng duyệt của factory tạo approval thẳng vào store, nên **không gửi thông báo nào**: hệ thống
bên ngoài không biết có việc cần duyệt.

## 2. Nguyên tắc

1. **Đóng mặc định.** Không khai người duyệt ngoài nào thì endpoint không nhận gì. Không có khóa mặc định.
2. **Người duyệt ngoài là một tích hợp, không phải một người.** Ghi nhận là `ext:<id>`, được cấp quyền
   hẹp và khai rõ.
3. **Một đường áp dụng quyết định.** Console và webhook dùng chung: kiểm quyền, ghi audit trước,
   chỉ đổi từ `pending`, chạy hook.

## 3. Cấu hình (`aegis_routing.yaml`)

```yaml
routes:
  - workspace_id: ws_payments
    external_deciders:
      - id: pagerduty
        secret_env: AEGIS_DECIDER_PAGERDUTY_PAYMENTS
        actions: [factory.gate]
        decisions: [deny]        # mặc định; thêm approve nếu muốn
        max_risk: write.shared
```

- Khóa đọc từ biến môi trường, tối thiểu 32 byte. Thiếu hoặc ngắn thì người duyệt đó bị tắt và gateway
  ghi log lúc khởi động.
- `actions` bắt buộc, không có ký tự đại diện.
- `id` là duy nhất trên toàn file, mỗi `id` thuộc đúng một workspace.

**Không bao giờ duyệt được qua webhook**, dù khai gì:
`factory.improvement` (cần một người trong nhóm duyệt), `acp.permission:*` (cần chọn phương án và trả
lời cho node), và mức rủi ro cao hơn `write.shared`.

## 4. Giao thức

```
POST /api/v1/webhooks/approvals/{decider_id}
X-AEGIS-Timestamp: 1766750000
X-AEGIS-Signature: v1=<hex HMAC-SHA256(khóa, "in.v1\n{decider_id}\n{timestamp}\n{body}")>

{"approval_id":"apr_…","decision":"approve","reason":"…","actor":"tên người bấm, chỉ để tham khảo"}
```

Tiền tố `in.v1` làm chữ ký chiều về khác chiều đi, nên thông báo gửi đi không dùng ngược lại được.
Thời gian lệch quá 5 phút thì từ chối.

| Mã | Khi nào |
|---|---|
| 200 | Đã áp dụng, hoặc cùng người duyệt gửi lại đúng quyết định cũ |
| 400 | Body sai, `decision` khác `approve`/`deny` |
| 401 | Người duyệt lạ hoặc bị tắt, chữ ký sai, quá hạn thời gian (không phân biệt) |
| 403 | `action` hoặc mức rủi ro ngoài quyền |
| 404 | Không có approval, hoặc thuộc workspace khác (không phân biệt) |
| 409 | Đã được quyết định khác, hoặc hết hạn |
| 503 | Không ghi được audit; quyết định không được lưu |

Không cần `Idempotency-Key` hay bảng nonce: approval chỉ đổi được từ `pending` một lần, và
`approval_id` nằm trong phần được ký.

`/api/v1/webhooks/approvals` (không có `decider_id`) tiếp tục trả 401.

## 5. Thay đổi trong mã

| File | Việc |
|---|---|
| `internal/approval/routing.go` | Đọc và kiểm `external_deciders` |
| `internal/approval/webhook_receiver.go` | Giao thức mới, bỏ `dispatch` |
| `internal/router/approval.go` | Tách phần áp dụng quyết định thành một hàm dùng chung |
| `cmd/gateway/main.go` | Đăng ký route **trước** nhóm bearer và trước route F19 |
| `cmd/gatewayd/wire_approvals.go` (mới) | Gửi `approval.pending` khi factory mở cổng |

Khi cài đặt: phần giao thức nằm ở `internal/approval/external.go`, route ở
`internal/router/approval_webhook_routes.go`. Thông báo cổng factory không qua lọc mức thông báo
(`muted`).

Không cần migration. Cổng factory nhận quyết định qua vòng quét sẵn có (`svcPollPendingGates`).

## 6. Kiểm thử

- Đúng khóa: cổng factory mở, work item đi tiếp; từ chối thì chạy lại bước kèm lý do.
- Bị chặn: không cấu hình, khóa ngắn, chữ ký sai, chữ ký chiều đi, timestamp cũ, workspace khác,
  `action` ngoài danh sách, `factory.improvement`, `acp.permission:*`, `destructive`.
- Gửi lại: cùng quyết định trả 200, quyết định ngược trả 409, hook chỉ chạy một lần.
- Audit hỏng thì approval vẫn `pending`.
- Một kịch bản trọn vòng qua HTTP.

## 7. Rủi ro còn lại

| Rủi ro | Ghi chú |
|---|---|
| Lộ khóa là duyệt được trong phạm vi đã khai | Phạm vi theo workspace và `action`; đổi khóa bằng cách đổi biến môi trường rồi khởi động lại |
| Không biết chắc ai là người bấm | `actor` không được xác thực, chỉ lưu trong `reason` |
| Người tạo work item tự duyệt qua hệ thống ngoài | Cổng factory do `system:foreman` yêu cầu nên quy tắc cấm tự duyệt không chặn, kể cả trên console hiện nay |

## 8. Cần chốt

1. **Cho `deny` và `approve`, hay chỉ `deny`?** Chỉ `deny` thì lộ khóa chỉ làm dừng việc chứ không cho
   việc đi tiếp. Đề xuất: cho cả hai, người vận hành tự chọn bằng `decisions: [deny]` (mặc định chỉ `deny`).
2. **Có cần gửi thông báo khi factory mở cổng trong cùng đợt này?** Đề xuất: có, thiếu nó thì webhook
   không dùng được cho factory.
3. **Slack/PagerDuty gửi theo định dạng riêng, không ký được theo mục 4.** Đề xuất: đợt này chỉ làm
   giao thức chung; bộ chuyển đổi cho từng dịch vụ làm sau khi có nhu cầu.

Ngoài phạm vi: `AEGIS_WEBHOOK_SECRET` mặc định ở chiều gửi đi (đã ghi trong PRD, mức P1).
