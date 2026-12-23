# F16 wiring notes — gatewayd / NATS tap / tick

Phạm vi thay đổi: `cmd/gatewayd/main.go`, `cmd/gateway/nats_consumer.go`, tài liệu này.

## Đã nối
- Khi `AEGIS_PG_DSN` được set: tạo `pgxpool` (Ping fail-closed, `pgxpool.New` + `Ping` 10s), `definition.NewPostgresStore`, `workitem.NewPostgresStore`, `workitem.NewService` với `Store/Factory/Enqueuer/Budget/Approvals/Ledger`, `Resolver=nil`, `ReplySink=nil`. `GateTTLSeconds` đọc `AEGIS_GATE_TTL_SECONDS`, `StageTimeout` đọc `AEGIS_STAGE_TIMEOUT` (sai định dạng thì log và dùng mặc định của service).
- `gateway.Config` nhận `WorkItemService`, `FactoryStore`, `FactoryGit` (`definition.NewGitClient()`); khi DSN không set cả ba giữ nil đúng kiểu interface để không mount route/MCP.
- Ticker `workitem.Service.Tick` mỗi 10s, context dẫn xuất từ `mainCtx` (cancel khi shutdown), timeout 30s mỗi lượt.
- NATS tap: `gateway.SetRunEventListener` được gọi trước `gateway.NewApp`; consumer buffer stdout theo run (tail 256 KiB, tối đa 4096 run), khi gặp event terminal (`completed/finished/failed/orphaned`, chuẩn hoá `run.` prefix) gọi listener với `RunEvent{RunID, State, OutputText, ErrCode, ErrMsg, ...}`. Listener gọi `svc.OnRunTerminal` cho `run_id` bắt đầu bằng `run_`; `workitem.ErrNotFound` được bỏ qua im lặng (run không thuộc F16).
- Không mở execution path thứ hai: mọi dispatch vẫn qua `queue.New(cfg.RedisAddr)`/`Enqueue` của hệ run hiện có; Redis không sẵn thì service nhận Enqueuer nil và chuyển work item sang `blocked dispatch_failed` như thiết kế.

## Khoảng trống / quyết định thay thế
- **GateHook**: `router.ApprovalDeps` hiện chưa có trường `GateHook` (và `cmd/gateway/main.go` ngoài lane). Thay vì sửa router, `gatewayd` bọc `ApprovalStore` bằng `gateHookedApprovalStore`: sau khi `Update` persist thành công và `Action == "factory.gate"`, gọi `svc.OnGateApproval`; lỗi hook chỉ log vì `Tick` poll gate pending là lưới an toàn. Wrapper cũng bao nhánh escalation auto-deny (`storeAdapter.Update`). Khi thêm `GateHook` thật vào `ApprovalDeps`, có thể bỏ wrapper và truyền hook trực tiếp.
- Lưu ý thứ tự: escalation hiện audit sau `Update`, nên hook F16 chạy trước dòng audit `approval.auto_deny`; quyết định đã persist và hook idempotent theo `gate_decisions.decision=pending`.

## Tin cậy NATS (F16-F5)
- Tap chỉ được kích hoạt khi URL NATS có scheme `tls://` **và** có credentials trong URL (`user:pass@` hoặc token). `nats://` (plaintext) hoặc thiếu credentials: consumer log cảnh báo rõ và **không** giao event cho listener; SSE/budget/RunStore vẫn chạy như cũ. `IsTrustedNatsBus` kiểm tra đúng URL truyền vào `nats.Connect` nên không tin cấu hình không thực sự được áp dụng.
- Production cần đặt `NATSURL=tls://user:pass@host:4222` (hoặc token) kèm cấu hình TLS tương ứng; nếu chưa có, work item vẫn reconcile được nhờ ticker poll `gate_decisions`/`GateApprovals` và timeout stage, nhưng run terminal từ NATS sẽ không tự đẩy tiến trình cho tới khi bus được bảo vệ.
- Giới hạn còn lại: tap không tự đối chiếu `workspace_id`/`task_id` trong envelope; service chỉ claim `stage_run` theo cặp `run_<suffix>` ↔ `stgr_<suffix>` đã tồn tại trong DB và claim nguyên tử. Khi bus đã được TLS+auth bảo vệ, kẻ ngoài không publish được; nếu cần phòng thủ nhiều lớp hơn, nên bổ sung kiểm tra workspace/task_id trong `OnRunTerminal` (thuộc `internal/factory/workitem`, ngoài lane này).

## Build
- `cmd/gatewayd/main.go` vẫn vấp 5 lỗi baseline trước F16 (`audit.NewBatchingLedger`, `audit.DefaultBatchSize`, `audit.DefaultBatchWait` — hiện ở dòng ~238/242). Không sửa theo yêu cầu lane.
- Đã kiểm chứng riêng phần F16 bằng `go build -overlay` với bản vá tạm chỉ thay khối audit baseline (không sửa file repo): exit 0.
