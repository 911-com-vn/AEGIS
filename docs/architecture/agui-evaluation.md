# Đánh giá giao thức AG-UI cho AEGIS Admin Console (`AG-25`)

> **Ngày:** 2026-12-29 · **Phạm vi:** Đánh giá theo kế hoạch `docs/superpowers/plans/2026-12-29-aegis-agno-adoption.md` (Đợt 4 — `AG-25`: *"AG-UI: chỉ viết đánh giá, rồi quyết định"*).

## 1. AG-UI là gì?
AG-UI (Agent–User Interaction Protocol) chuẩn hóa luồng sự kiện HTTP SSE từ agent runtime tới giao diện web (`RUN_STARTED`, `TEXT_MESSAGE_*`, `TOOL_CALL_*`, `STATE_SNAPSHOT`, `STATE_DELTA`, `RUN_FINISHED`, `RUN_ERROR`) và hỗ trợ nối lại trạng thái hội thoại giữa frontend CopilotKit / client bên thứ ba với backend agent.

## 2. Đối chiếu với hạ tầng hiện tại của AEGIS

| Khía cạnh | AEGIS hiện tại (`main`) | AG-UI | Nhận xét |
|---|---|---|---|
| **Truyền sự kiện thời gian thực** | SSE `/api/v1/runs/:id/events` + `Last-Event-ID` + Redis Event Stream nhiều gateway (`AG-15`) | HTTP SSE chuẩn hóa JSON event | AEGIS đã có multi-gateway resumable SSE + writer-generation fencing, đáp ứng đủ yêu cầu vận hành |
| **Điều khiển giữa phiên & HITL** | Approval Broker (`F5`), ACP `onPermission` NATS request-reply, `needs_input` (`AG-04`), live steering (`_session/steering`) | Tool-call confirmation / state resume | Cơ chế duyệt của AEGIS gắn cứng với bất biến **D7** (chỉ con người duyệt, lưu sổ audit nối chuỗi băm R1/R3); không thể chuyển trách nhiệm phê duyệt sang client state của AG-UI |
| **Hệ sinh thái UI** | `admin-console` React + Vite tự chủ nhúng trong `gatewayd` (`internal/console/dist`) | CopilotKit / React widget bên thứ ba | AEGIS hướng tới Control Plane vận hành & Software Factory, không bán SDK chat widget nhúng vào web công cộng |

## 3. Quyết định đề xuất: **DEFER (Chưa triển khai trong v1, giữ dạng adapter tùy chọn sau Đợt 5)**
- **Không** thay thế luồng SSE hiện tại của `admin-console` bằng AG-UI (tránh chi phí viết lại `EventStream.tsx` và rủi ro lệch ngữ nghĩa với Approval Broker / Audit).
- **Khi nào nên xem xét lại:** Khi `cmd/opsrunner` (`AG-23`) mở rộng sang các giao diện chat nghiệp vụ nhúng vào cổng nội bộ của phòng ban (ERP/CRM/Intranet) sử dụng CopilotKit hoặc frontend ngoài. Khi đó chỉ cần viết một **thin translator** chuyển đổi từ `internal/stream` SSE event của AEGIS sang khung AG-UI mà không sửa Control Plane.
