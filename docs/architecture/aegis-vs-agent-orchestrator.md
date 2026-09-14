# AEGIS vs Agent Orchestrator — so sánh có số liệu (cập nhật 2026-09-14)

> Số liệu cấu trúc lấy từ hai indexer độc lập (codegraph + gitnexus) trên CẢ HAI
> repo. AEGIS và agent-orchestrator đều đã được index đồng bộ tại thời điểm viết.
> Tính năng là tổng hợp từ đọc source thật, không phải từ README.

## 1. Quy mô & cấu trúc

| Tiêu chí | AEGIS | Agent Orchestrator | Tỉ lệ |
|---|---|---|---|
| File (gitnexus) | 360 | 3.206 | 8,9× |
| Node | 4.100 | 61.204 | 14,9× |
| Edge | 10.197 | 224.840 | 22× |
| Edge / node | 2,49 | 3,67 | 1,47× |
| Community (chức năng) | 167 | 2.558 | 15× |
| Flow (luồng thực thi) | 132 | 300 | - |
| Luồng sâu nhất | 5 bước | 8 bước | - |
| Chu trình import | 0 | 5 (đều ở TypeScript) | - |
| Cohesion module tệ nhất | 0,444 (Router) | 0,163 (Session_manager) | AEGIS tốt hơn 2,7× |
| interface | 43 | 631 | 14,7× |
| route | 52 | 382 | 7,3× |
| struct | 141 | 2.963 | 21× |
| function | 801 | 15.041 | 18,8× |
| method | 308 | 7.596 | 24,7× |

Ngôn ngữ chính (codegraph): AEGIS = Go (198) + node-daemon JS (70) + TS frontend (40);
AO = Go (1.368) + Electron TypeScript/TSX (1.308) + JS (39) + Swift (3).

## 2. Kiến trúc runtime

| Khía cạnh | AEGIS | Agent Orchestrator |
|---|---|---|
| Hình thái | Hạ tầng governance phân tán: Gateway (Go) + node-daemon (JS) + 3 plane | App desktop (Electron) + daemon local |
| Hàng đợi & event | NATS/JetStream + Redis/Asynq + Postgres + pgvector | SQLite + CDC (trigger -> change_log -> poller -> SSE) |
| Cách ly agent | Docker container envelope (read-only, non-root, cap-drop, §11.2) | git-worktree (không container) |
| Event | Envelope §5.1 (schema_version, seq, ULID event_id), SSE resume qua Last-Event-ID | change_log + poller -> SSE |
| Ledger | audit_ledger append-only, hash chain (S6) | không có ledger hash-chain |
| Multi-node | Có: lane-queue Asynq, node Active/standby, budget tree §10.5 | Single-node local daemon |
| Knowledge | Knowledge plane pgvector (RAG + tóm tắt) | không có RAG plane |
| Hooks | UserPromptSubmit/Stop (bơm dossier), matrix hook/proxy/wrapper | PreToolUse/PostToolUse/PostToolUseFailure/PermissionRequest... (10 hook) |
| Capability engine | Bảng dữ liệu engine_matrix + capabilities trên engine | Port/interface Go (ports/agent.go: 6 method + ~20 interface tuỳ chọn) |
| Model | Khám phá từ /models + fingerprint cache (deepseek) | AgentModelCatalog + discovery + fingerprint |

## 3. Tính năng

| Tính năng | AEGIS | AO |
|---|:---:|:---:|
| Điều phối nhiều agent/harness | ✓ (5 engine) | ✓ (27 harness) |
| Session continuity / resume | ✓ (§15.3) | ✓ |
| Chuyển harness giữa chừng (agent switching) | ✗ | ✓ (module khó nhất, cohesion 0,163) |
| Phê duyệt / approval plane | ✓ (approval.requested) | ✓ (PermissionRequest + tool allow/deny + permission mode) |
| Chỉ-đọc cưỡng chế ở CLI | ✓ (tool_policy, fail-closed R11) | ✓ (AllowedTools/DisallowedTools) |
| Audit bằng chứng | ✓ (hash-chain) | ✗ |
| Knowledge/RAG | ✓ (pgvector) | ✗ |
| Budget/tenant/giới hạn | ✓ (§10.5) | ✗ |
| Multi-node cluster | ✓ | ✗ |
| ACP (agent-client-protocol) | ✗ | ✓ (acp adapter) |
| PR/review SCM | ✓ (có scm/review) | ✓ |
| Model discovery | ✓ (deepseek) | ✓ (mọi engine) |
| Load-bearing rules có test gate | ✓ (R1–R12) | ✓ (drift gate: api-drift, sqlc-drift) |

## 4. Đã áp dụng gì từ AO sang AEGIS (phiên này, 7 mục)

1. Nối hook strategy cho claude (daemon suy từ planDispatch).
2. Preflight binary lúc dispatch.
3. Khám phá model từ provider + fingerprint.
4. Tool policy fail-closed cho profile read-only.
5. Capability trên engine, bỏ map song song.
6. Gom load-bearing rules một trang + test gate (R1–R12).
7. Test ràng buộc bảng ↔ runtime (bắt lỗi "matrix xanh nhưng daemon chạy wrapper").

## 5. Đánh giá trung thực

- AO thắng ở bề rộng và độ chín sản phẩm (app thật, 27 harness, agent switching,
  ACP, model catalog toàn diện). Là sản phẩm đang chạy.
- AEGIS thắng ở kỷ luật kiến trúc đo được: 0 chu trình vs 5; cohesion tệ nhất tốt hơn
  2,7×; có audit hash-chain, knowledge RAG, multi-node - những thứ AO không có.
- Điểm AO cần đọc thêm nếu tiếp tục: adapters/chatdriver/acp (lối thoát parse-stdout),
  lifecycle/manager.go (fact reducer), session_manager (agent switching - bằng chứng
  cohesion 0,163).
