# AEGIS — Runbook vận hành (pilot/production)

> Tài liệu hướng dẫn đưa hệ thống lên thật và xử lý sự cố. Mọi con số "chuẩn" ở
> đây đều có test trong repo (xem load-bearing-rules.md).

## 1. Kiến trúc vận hành (một dòng)

- **gateway** (Go): HTTP API + SSE hub + audit ledger + budget; nối NATS/Redis/Postgres.
- **node-daemon** (JS): nhận dispatch từ NATS, chạy engine (container / host / api),
  phát event ngược NATS.
- **Dependency**: NATS (event bus, JetStream), Redis + Asynq (queue/cluster),
  Postgres + pgvector (state / audit / knowledge).

## 2. Khởi động hệ thống (dev / pilot)

1. Bật dependencies: NATS (PHẢI bật JetStream -js, xem §4), Redis, Postgres+pgvector.
2. Migrate: bash db/migrations/run.sh (bất biến - một txn/file, sha256, R7).
3. **healthcheck là cổng đi** - phải all-pass trước khi chạy gateway/daemon:
   AEGIS_WORKSPACE_SRC=. AEGIS_NATS_URL=nats://... AEGIS_REDIS_URL=redis://...
   AEGIS_PG_URL=postgres://... node node-daemon/healthcheck.mjs
4. Gateway: go run ./cmd/gateway (hoặc binary đã build).
5. Mỗi node: node node-daemon/daemon.mjs --node-id=<id> --nats-url=nats://...

## 3. Biến môi trường (bắt buộc)

| Biến | Dùng bởi | Bắt buộc |
|---|---|---|
| AEGIS_NATS_URL | daemon + gateway | có |
| AEGIS_REDIS_URL | gateway (queue) | tuyến queue |
| AEGIS_PG_URL | gateway (ledger/state) | có |
| AEGIS_WORKSPACE_SRC | daemon | có |
| AEGIS_AGENT_SESSIONS | daemon (session volume) | có |
| AEGIS_WORKER_IMAGE | daemon (container engine) | nếu dùng claude/codex |
| DEEPSEEK_API_KEY / DEEPSEEK_BASE_URL / DEEPSEEK_MODEL | daemon (api engine) | nếu dùng deepseek |
| AEGIS_CLAUDE_STAGE / AEGIS_CLAUDE_HOST_HOME | daemon (staging claude) | nếu dùng claude |

Tuỳ chọn: AEGIS_PROFILE (readonly tool policy), AEGIS_PREFLIGHT_DISABLED (fail-open),
AEGIS_READONLY_DISALLOWED_TOOLS, AEGIS_HOOK_LOG / AEGIS_HOOK_EVENTS (debug).

## 4. NATS phải bật JetStream

Durable consumer gateway_run_consumer trên stream AEGIS_RUN_EVENTS (hoặc stream khác cùng
subject aegis.v1.*.run.>) đảm bảo **T2**: event phát khi gateway down vẫn replay khi restart
- test TestNatsConsumerDurableReplayT2. Nếu NATS chạy -js=false, consumer rơi về core NATS
(ephemeral) và MẤT replay; log nói rõ. Healthcheck NATS PING không chứng minh JetStream -
kiểm bằng "nats stream ls" hoặc chạy test gateway.

## 5. Deploy

1. Cổng: make all (lint + test + healthcheck) xanh, và healthcheck 5/5 trên hạ tầng đích.
2. Build worker image: docker build -f docker/Dockerfile.aegis-worker -t company/aegis-worker:vX .
3. AEGIS_WORKER_IMAGE=company/aegis-worker:vX bash scripts/verify-mcp-bins.sh.
4. Migrate: bash db/migrations/run.sh.
5. Bật gateway → daemon. Model lấy từ /models (R12); preflight fail-fast (R8).

## 6. Rollback

- Code: git revert <release>. Migration bất biến (R7) nên revert code không chạm DB đã migrate.
- DB: KHÔNG sửa file migration đã apply (sha256). Muốn hồi một đổi schema: viết migration mới đảo ngược, không xoá file cũ.
- Vận hành: dừng daemon mới. Event trong JetStream durable giữ nguyên - gateway restart resume (T2).

## 7. Backup & khôi phục audit ledger

- audit_ledger là **append-only** + hash chain (S6, R3). Backup = export để xác minh, không sửa.
- Backup: pg_dump -t audit_ledger ... | gzip > backup-<date>.sql.gz.
- Verify: restore vào Postgres tạm rồi chạy test integrity (TestAuditLedgerIsAppendOnly / VerifyChain) - chỉ coi hợp lệ khi VerifyChain pass.
- Không bao giờ UPDATE/DELETE dòng audit (append-only) - làm vậy phá chain.

## 8. Incident - xử lý nhanh

| Triệu chứng | Điều tra |
|---|---|
| Node không nhận việc | healthcheck.mjs → NATS + staging + image |
| Run không emit event | stream AEGIS_RUN_EVENTS + durable gateway_run_consumer (JetStream) |
| Model HTTP 4xx | model id sai (R12) → GET /models, set DEEPSEEK_MODEL |
| Dispatch bị drop | standby gate (shouldSpawn, cluster Active) - F9.1 |
| Hook không bơm dossier | staging đã merge hooks (claude: strategy hook)? |

## 9. Người chịu trách nhiệm

Ai deploy người đó là incident owner. Trước khi lên: healthcheck + make all. Nghi ngờ
durability → chạy test gateway trước khi tuyên bố "xong".
