# AEGIS — Runbook vận hành (pilot/production)

> Tài liệu hướng dẫn đưa hệ thống lên thật và xử lý sự cố. Mọi con số "chuẩn" ở
> đây đều có test trong repo (xem load-bearing-rules.md).

## 1. Kiến trúc vận hành (một dòng)

- **gateway** (Go): HTTP API + SSE hub + audit ledger + budget; nối NATS/Redis/Postgres.
- **node-daemon** (JS): nhận dispatch từ NATS, chạy engine (container / host / api),
  phát event ngược NATS.
- **Dependency**: NATS (event bus, JetStream), Redis + Asynq (queue/cluster),
  Postgres + **pgvector** (state / audit / knowledge).
  **pgvector la dieu kien bat buoc**: migration 0009_knowledge_records tro di dung
  CREATE EXTENSION vector - PG khong co pgvector thi runner dung o 0009 (ON_ERROR_STOP).

## 2. Khởi động hệ thống (dev / pilot)

1. Bật dependencies: NATS (PHẢI bật JetStream -js, xem §4), Redis, Postgres+pgvector.
2. Migrate: bash db/migrations/run.sh (bất biến - một txn/file, sha256, R7).
3. **healthcheck là cổng đi** - phải all-pass trước khi chạy gateway/daemon:
   AEGIS_WORKSPACE_SRC=. AEGIS_NATS_URL=nats://... AEGIS_REDIS_ADDR=host:port
   AEGIS_PG_DSN=postgres://... node node-daemon/healthcheck.mjs
4. Gateway: go run ./cmd/gateway (hoặc binary đã build).
5. Mỗi node: node node-daemon/daemon.mjs --node-id=<id> --nats-url=nats://...

## 3. Biến môi trường (bắt buộc)

| Biến | Dùng bởi | Bắt buộc |
|---|---|---|
| AEGIS_NATS_URL | daemon + gateway | có |
| AEGIS_REDIS_ADDR | gateway (queue Asynq + occurrence lock + sự kiện của run) | tuyến queue |
| AEGIS_PG_DSN | gateway (ledger/state) | có |
| DATABASE_URL | db/migrations/run.sh | có (khi migrate) |
| AEGIS_NODE_TOKEN | daemon + gateway (cùng một giá trị) | có |
| AEGIS_WORKSPACE_SRC | daemon | có |
| AEGIS_AGENT_SESSIONS | daemon (session volume) | có |
| AEGIS_WORKER_IMAGE | daemon (container engine) | nếu dùng claude/codex |
| DEEPSEEK_API_KEY / DEEPSEEK_BASE_URL / DEEPSEEK_MODEL | daemon (api engine) | nếu dùng deepseek |
| AEGIS_CLAUDE_STAGE / AEGIS_CLAUDE_HOST_HOME | daemon (staging claude) | nếu dùng claude |

Tuỳ chọn: AEGIS_PROFILE (readonly tool policy), AEGIS_PREFLIGHT_DISABLED (fail-open),
AEGIS_READONLY_DISALLOWED_TOOLS, AEGIS_HOOK_LOG / AEGIS_HOOK_EVENTS (debug).

Bảo mật và quan sát (gateway, trừ khi ghi khác):

| Biến | Tác dụng | Khi không đặt |
|---|---|---|
| AEGIS_CORS_ALLOWED_ORIGINS | Origin trình duyệt được gọi API, cách nhau bằng dấu phẩy | Không origin nào; console đi kèm gateway vẫn chạy |
| AEGIS_METRICS_TOKEN | Bearer token để Prometheus đọc `/metrics` | Chỉ client loopback đọc được |
| AEGIS_TLS_CLIENT_CA_FILE | CA ký chứng chỉ node; bật thì mỗi node phải có chứng chỉ với CN hoặc DNS name bằng `--node-id` | Node chỉ cần token dùng chung |
| AEGIS_TLS_CLIENT_CRL_FILE | File PEM liệt kê chứng chỉ node đã thu hồi; đọc lại mỗi 30 giây | Không chứng chỉ nào bị thu hồi |
| AEGIS_NODE_TLS_CERT_FILE / AEGIS_NODE_TLS_KEY_FILE | daemon: chứng chỉ của node | Không gửi chứng chỉ |
| AEGIS_NODE_TLS_CA_FILE | daemon: CA của gateway nếu là CA riêng | CA hệ thống |
| AEGIS_PERMISSIONS_PATH | File chính sách cho công cụ MCP (allow / ask / deny) | Chính sách dựng sẵn: công cụ đọc chạy ngay, còn lại phải duyệt |
| AEGIS_MCP_URL | Địa chỉ `POST /mcp` của gateway nhìn từ nơi agent chạy (trong container), ví dụ `https://gateway.internal/mcp` | Agent trong run không có công cụ của gateway |
| AEGIS_RUN_TOKEN_KEY | Khóa ký token của run, ít nhất 32 ký tự; mọi gateway dùng chung một khóa | Khóa ngẫu nhiên: gateway khởi động lại thì agent đang chạy mất công cụ |
| AEGIS_GITHUB_TOKEN | Token để mở PR nháp cho factory có `x-aegis.publish` và trả lời issue. Hoặc GitHub App: `AEGIS_GITHUB_APP_ID`, `AEGIS_GITHUB_INSTALLATION_ID`, `AEGIS_GITHUB_APP_PRIVATE_KEY_PATH` | Không mở PR; việc xong dừng ở `publish_unavailable` |
| AEGIS_VERIFY_IMAGE | daemon: image chạy lệnh kiểm chứng | Image worker (`AEGIS_WORKER_IMAGE`) |
| AEGIS_AGENT_LANDLOCK | daemon: đặt `1` để chạy agent trong container dưới Landlock. Cần image worker build lại (có `aegis-runner`) và nhân Linux 5.13 trở lên; thiếu thì run thất bại | Agent đọc, ghi được toàn bộ thư mục phiên, gồm log, lease và file của run khác |
| AEGIS_ARTIFACT_S3_BUCKET | Lưu artifact mới vào S3 thay vì `AEGIS_ARTIFACT_DIR`. Artifact cũ vẫn đọc từ `AEGIS_ARTIFACT_DIR`, nên giữ lại thư mục đó. Cần `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY` (và `AWS_SESSION_TOKEN` nếu dùng khóa tạm). Tùy chọn: `AEGIS_ARTIFACT_S3_REGION` (mặc định `us-east-1`), `AEGIS_ARTIFACT_S3_ENDPOINT` (MinIO, R2), `AEGIS_ARTIFACT_S3_PREFIX`, `AEGIS_ARTIFACT_S3_PATH_STYLE=1` | Artifact lưu trên đĩa của gateway |
| AEGIS_EMBED_URL / AEGIS_EMBED_MODEL / AEGIS_EMBED_API_KEY | API embedding kiểu OpenAI (`<URL>/embeddings`), tối đa 1536 chiều | Tắt tra cứu tri thức |

- Gateway đứng sau reverse proxy cùng máy: phải đặt `AEGIS_METRICS_TOKEN`, vì
  khi đó mọi request đều đến từ loopback.
- Bật chứng chỉ node: cấp chứng chỉ cho các node trước, rồi mới đặt
  `AEGIS_TLS_CLIENT_CA_FILE` trên gateway.
- Thu hồi một node: chạy `scripts/revoke-node-cert.sh ca.pem ca-key.pem
  <thư-mục> node.pem`, rồi chép `<thư-mục>/crl.pem` vào chỗ
  `AEGIS_TLS_CLIENT_CRL_FILE` trỏ tới. Gateway ngắt node đó trong khoảng 40
  giây, không cần khởi động lại. Giữ lại `<thư-mục>`: danh sách sau dựa vào nó.
  Lần đầu, chạy lệnh không kèm `node.pem` để có danh sách rỗng rồi khởi động lại
  gateway với biến này.
- Thu hồi chứng chỉ chỉ chặn tunnel. Node vẫn giữ `AEGIS_NODE_TOKEN` và mật khẩu
  NATS dùng chung; nếu node bị lộ thì phải đổi cả hai trên mọi node.
- Cảnh báo ngân sách chỉ tính run của Software Factory, và chỉ ở workspace đã
  đặt hạn mức chung (`shared_limit_usd`).
- Run chuyển sang `ORPHANED` khi node mất liên lạc 30 giây. Run có thể vẫn chạy:
  node quay lại thì trạng thái tự cập nhật, và vẫn hủy được run đó.
- Node mất NATS thì tự nối lại mãi và đọc bù các lệnh hủy bị lỡ. Nếu run đã hủy
  vẫn báo hoạt động sau 15 giây, gateway gửi lại lệnh mỗi 30 giây; tìm dòng log
  `still works after its cancel`.
- Sự kiện của run không gửi được lúc mất NATS nằm trong
  `$AEGIS_AGENT_SESSIONS/hook-spool-<node-id>.ndjson` và tự gửi đi, đúng thứ tự,
  khi có lại NATS. Đừng xóa file này khi còn dữ liệu. Quá 256 MB thì node chỉ giữ
  thêm sự kiện kết thúc run.
- Gateway chỉ coi run đã giao khi node xác nhận nhận việc trong 5 giây. Nếu không,
  run thử node khác, hoặc ở `QUEUED` và được giao lại khoảng mỗi 15–45 giây. Quá
  hạn chờ thì run thành `FAILED` kèm lý do: 1 giờ với run thường, 15 phút với
  stage của factory, 5 phút với run dùng egress broker. Tìm dòng log
  `node did not take the run` và `failed before it started`.
- Node khởi động trước NATS thì tự thử lại; tìm dòng log `cannot use NATS yet`.
  Gateway cũng vậy; tìm `not connected, trying again`. Trong lúc đó run mới chờ
  trong hàng đợi, và lệnh hủy được gửi khi có NATS.
- Người khởi chạy một run được duyệt quyền mà chính run đó xin. Nhật ký audit
  ghi lại: tìm dòng `approval.*` có `principal_id` bằng `run_started_by`.
  Chạy migration `0035` trước khi khởi động gateway mới, vì thiếu cột này thì
  mọi lần ghi audit đều lỗi.
- Công cụ MCP phải duyệt trả 202 kèm `approval_id`. Sau khi người khác duyệt,
  gọi lại đúng công cụ và tham số đó với header `X-Aegis-Approval-Id`; mỗi lần
  duyệt chỉ chạy một lần, trong 1 giờ kể từ lúc xin. Cần Postgres và migration
  `0036`.
- Chạy migration `0039` trước khi khởi động gateway mới. Thiếu cột này thì mọi
  lần ghi trạng thái run đều lỗi.
- Agent trong run có danh tính riêng (`agt_run_...`) nếu run do người khởi chạy,
  nên người đó duyệt được yêu cầu của nó. Từ chối một lần gọi công cụ không dừng
  run. Khóa tài khoản người khởi chạy thì agent mất công cụ ngay.
- Token của run đi qua NATS cùng nội dung việc; đặt `AEGIS_MCP_URL` là `https`
  khi agent và gateway không cùng máy.
- Gọi công cụ qua `POST /mcp`: `aegis_await` chờ tối đa 4 phút mỗi lần, và ID
  duyệt truyền bằng tham số `approval_id`.
- `aegis_await` giữ kết nối tối đa 10 phút (`timeout_ms`) và không gửi gì trong
  lúc chờ. Proxy đứng trước gateway phải cho phép kết nối im lặng lâu hơn thế,
  hoặc agent phải đặt `timeout_ms` ngắn hơn.
- Muốn công cụ nào chạy không cần duyệt: chép `deploy/aegis_permissions.yaml`,
  đổi `decision` của nó thành `allow`, rồi trỏ `AEGIS_PERMISSIONS_PATH` vào đó.
- Đổi model embedding thì phải tạo lại vector đã lưu; vector của hai model
  không so sánh được với nhau.
- `POST /api/v1/runs` bắt buộc có `Idempotency-Key` (header hoặc
  `idempotency_key` trong body); thiếu thì trả 400.

**Định dạng giá trị - đọc kỹ, đã từng gây bug:**

- `AEGIS_REDIS_ADDR` là **`host:port`** (ví dụ `127.0.0.1:6379`), KHÔNG phải URL.
  Mọi consumer đều dùng dạng này: Asynq (`RedisClientOpt.Addr`), cycle detector
  (`internal/budget/redis.go`), occurrence lock (`internal/automation/lock.go`),
  healthcheck. Dạng `redis://user:pass@host:port` cũng được chấp nhận ở
  occurrence lock và healthcheck, nhưng `host:port` là dạng chuẩn.
  Sai dạng -> lock chống double-fire của automation fail lúc parse và gateway
  chạy tiếp KHÔNG có lock (chỉ có 1 warning trong log).
- `AEGIS_PG_DSN` là **URL** `postgres://user:pass@host:port/db`. Không cần mật
  khẩu trong DSN nếu máy đã có file `.pgpass` (Windows: `%APPDATA%\postgresql\pgpass.conf`).
- `AEGIS_NODE_TOKEN` là secret dùng chung để node mở tunnel (tạo bằng
  `openssl rand -hex 32`). Gateway không có biến này sẽ **từ chối mọi node**
  (401), trừ node loopback khi `AEGIS_DEV_AUTH=1`. Khi nâng cấp: đặt biến trên
  các node trước, rồi mới đến gateway. Token đi trong header nên production phải
  dùng `wss://`.
- `DATABASE_URL` (dùng cho `db/migrations/run.sh`) và `AEGIS_PG_DSN` là **hai tên
  khác nhau cho cùng một database** - đặt cùng giá trị.

- Sửa prompt của run đang chờ (`PATCH /api/v1/runs/:id/prompt`): bản sửa được giữ trong bộ nhớ của gateway đã
  nhận run. Khi chạy nhiều gateway, gateway khác giao run thì bản sửa **bị bỏ qua**, nên chỉ dùng khi chạy một
  gateway.
- Luật cấm (`/api/v1/workspaces/:ws/authz/rules`, hoặc mục **Luật cấm** ở màn Principals): mọi gateway nạp lại
  trong 5 giây. `AEGIS_AUTHZ_DENY_MODE=observe` thì chỉ ghi log. Luật áp cho factory và những thứ thuộc nó;
  danh sách approval chưa được lọc theo luật.

## 4. NATS phải bật JetStream

Durable consumer gateway_run_consumer trên stream AEGIS_RUN_EVENTS (hoặc stream khác cùng
subject aegis.v1.*.run.>) đảm bảo **T2**: event phát khi gateway down vẫn replay khi restart
- test TestNatsConsumerDurableReplayT2. Nếu NATS chạy -js=false, consumer rơi về core NATS
(ephemeral) và MẤT replay; log nói rõ. Healthcheck NATS PING không chứng minh JetStream -
kiểm bằng "nats stream ls" hoặc chạy test gateway.

**Xem run qua nhiều gateway.** Durable consumer ở trên dùng chung cho mọi gateway: mỗi sự
kiện chỉ tới một gateway, để trạng thái và chi phí được ghi đúng một lần. Vì vậy mỗi gateway
còn có một ordered consumer riêng (tạm thời, không tên cố định) đọc mọi sự kiện theo đúng thứ
tự và ghi vào Redis Stream; bản ghi đầu tiên được giữ, bản sau bị bỏ. Client nối lại bằng
`Last-Event-ID` qua gateway nào cũng được. Tài khoản NATS của gateway phải được phép tạo
consumer; nếu không, log có dòng `cannot follow all run events` và người xem có thể nhận sự
kiện sai thứ tự khi có từ hai gateway.

- Khóa trong Redis: `aegis:run-events:{<run_id>}` (thêm `:state`, `:ids`) và
  `aegis:run-events:position`. Mỗi run giữ 2000 sự kiện mới nhất, 6 giờ kể từ sự kiện cuối,
  hoặc 10 phút sau khi run kết thúc. Mỗi run có thể chiếm vài MB; tính vào bộ nhớ Redis và
  không đặt `maxmemory-policy` loại khóa tùy ý, vì hàng đợi Asynq cũng ở đó.
- Redis mất: run không bị ảnh hưởng, người đang xem vẫn nhận sự kiện từ bộ nhớ gateway. Log có
  đúng một dòng `run events are not shared between gateways`, và `Redis is back` khi có lại. Sự
  kiện trong lúc mất (tối đa 10.000) được ghi bù. Trong lúc đó, nối lại qua gateway khác chỉ
  thấy những gì gateway đó có trong bộ nhớ.
- Phần này chỉ lo việc xem run. Các trạng thái khác của gateway vẫn nằm trong bộ nhớ từng tiến
  trình (danh sách node đang nối, đầu ra stage của factory, khóa chống gửi lặp...), nên **chưa
  chạy hai gateway cho production**.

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

## 7b. Kết quả dài và sự kiện gốc của run (migration `0073`)

- `tool_results`: kết quả công cụ MCP của gateway dài hơn 20.000 ký tự được giữ trọn (đã che số thẻ). Agent nhận
  phần đầu, 5 dòng cuối, kích thước và mã `res_...`, rồi đọc tiếp bằng `aegis_read_result`, tìm bằng
  `aegis_search_result`. Chỉ run tạo ra nó và các run con đọc được. Trần: 8 MB mỗi kết quả, 200 MB mỗi run.
  Quá trần hoặc lỗi database thì lời gọi vẫn thành công, kèm ghi chú là phần bị bỏ không được giữ.
- `run_events`: chữ của sự kiện run (lời agent, lệnh gọi công cụ, lỗi), ghi theo lô mỗi giây, tối đa 8 MB mỗi run.
  `aegis_search_history` tìm trên đó và trên tin nhắn của đúng work item của agent. Stage review mù bị từ chối;
  stage bắt đầu trước migration `0073` cũng vậy. Kết quả công cụ thành công của Claude trong container không nằm
  trong sự kiện node gửi về, nên không tìm được ở đây.
- Cả hai bảng bị xóa sau 7 ngày bởi việc dọn định kỳ của gateway. Đổi số ngày (quyền admin):
  `PUT /api/v1/system/retention/policies` với `{"table_name":"run_events","ttl_hours":336,"enabled":true}`.
- Xem dung lượng: `SELECT pg_size_pretty(pg_total_relation_size('run_events')), pg_size_pretty(pg_total_relation_size('tool_results'));`
- Log `runlog: N run events not written` nghĩa là sự kiện đang không ghi được. Run không bị ảnh hưởng; mất kết nối
  thì gateway thử lại, và nếu vẫn thiếu thì kết quả tìm kiếm báo rõ là run đó không đủ sự kiện.
- `/api/v1/mcp/read-tool-result` (kho trong bộ nhớ, chưa từng có dữ liệu) đã được bỏ.

## 8. Incident - xử lý nhanh

| Triệu chứng | Điều tra |
|---|---|
| Node không nhận việc | healthcheck.mjs → NATS + staging + image |
| Run không emit event | stream AEGIS_RUN_EVENTS + durable gateway_run_consumer (JetStream) |
| Agent quên việc run trước đã làm | Tìm `run.note` loại `session_replay`. Không có: xem log gateway `session replay` (cần JetStream, stream còn giữ sự kiện của run trước) |
| Run chạy nhưng màn hình xem không có sự kiện | log `run events are not shared` (Redis), `the feed of run events` (NATS), §4 |
| Model HTTP 4xx | model id sai (R12) → GET /models, set DEEPSEEK_MODEL |
| Dispatch bị drop | standby gate (shouldSpawn, cluster Active) - F9.1 |
| Việc dừng với lý do `service_account_*` | Tài khoản dịch vụ của factory đã bị thu hồi, tắt, đình chỉ hoặc hết hạn. Xem mục Tài khoản dịch vụ |
| Hook không bơm dossier | staging đã merge hooks (claude: strategy hook)? |

### Tài khoản dịch vụ

Danh tính cho máy, tích hợp và việc tự chạy. Quản trị viên quản lý ở màn Principals, hoặc qua
`/api/v1/service-accounts`. Cần Postgres (migration `0075`). Mọi thay đổi đều ghi audit.

- **Token** (`asa_…`) chỉ hiện một lần; gateway chỉ lưu SHA-256. Mặc định 90 ngày, tối đa 365 ngày, mỗi tài khoản
  tối đa 20 token còn hạn. Gửi trong header `Authorization: Bearer`, không gửi trong URL. Dùng được với `/api/v1`
  và các công cụ MCP. "Đổi token" làm token cũ hỏng ngay.
- **Quyền** là danh sách đóng: `factory.read`, `work_item.read`, `work_item.write`, `run.read`, `run.write`,
  `data.read`, `data.write`. Route nào không có trong `internal/router/service_account_scope.go` thì tài khoản
  không gọi được. Không bao giờ có quyền quản trị, duyệt, sửa định nghĩa factory, nâng ngân sách, tạo tài khoản
  hay token. Agent trong run do tài khoản khởi động cũng chỉ có các quyền này.
- **Tài khoản của một factory** chỉ chạm được factory đó, và không có quyền `run.*`, `data.*`.
- **Việc tự chạy:** chọn tài khoản cho factory ở màn Principals, hoặc cho một automation bằng
  `PUT /api/v1/service-accounts/assignments` với `{"target_kind":"automation","target_id":"…","account_id":"…"}`.
  Automation được ưu tiên hơn factory; `account_id` rỗng là bỏ chỉ định. Chỉ áp dụng cho việc tạo sau đó.
- **Thu hồi** có hiệu lực ở request kế tiếp và lần giao việc kế tiếp, trên mọi gateway dùng chung database. Việc
  đang chờ không chạy và dừng ở trạng thái `blocked` với lý do; automation của workspace ghi lý do vào `last_error`.
  Run đã nằm trên node vẫn chạy hết nhưng agent của nó mất công cụ của gateway; muốn dừng thì hủy run. Tắt rồi bật
  lại được, thu hồi thì không. Bật lại xong, trả lời vào việc bị chặn để nó chạy tiếp.
- **Hạn mức** theo kỳ của workspace (mặc định là tháng), nằm chung chỗ với hạn mức thành viên, nên màn hạn mức chi
  tiêu cũng hiện tài khoản. `0` là khóa. Không đặt thì theo mức mặc định của workspace, nếu workspace có đặt.
- Một địa chỉ IP thử quá 120 token sai trong một phút thì mọi token `asa_` từ địa chỉ đó nhận 429 đến phút sau.

## 9. Người chịu trách nhiệm

Ai deploy người đó là incident owner. Trước khi lên: healthcheck + make all. Nghi ngờ
durability → chạy test gateway trước khi tuyên bố "xong".

## 10. Ghi chu dieu tap (2026-09-14) - da chung minh

Ca ba phan cua pipeline da chay THAT, khong phai test-mock:

- Claude container E2E: dispatch engine=claude -> daemon -> preflight (image check) -> staging
  (strategy=hook, 2 hooks) -> spawn company/aegis-worker:v2.0 -> claude (OAuth host qua staging)
  -> stdout event -> completed exit_code=0 attempts=1.
- DeepSeek E2E (tai khoan da nap): dispatch engine=deepseek -> daemon -> model discovery
  (tim deepseek-flash) -> chat completion that -> 6 stdout event -> completed.
- Migration runner: 10/10 apply tren pgvector/pgvector:pg16 (Postgres that + vector ext).
- Healthcheck: 5/5 (staging + workspace + NATS PING + Redis PING + PG connect).

Con lai (chua dieu tap): gateway HTTP -> Asynq queue -> SSE front-end va claude trong cum
multi-node. La buoc deploy rieng, can config + auth console + Asynq worker + PG store.

## 11. Gateway - cong thuc deploy da dieu tap (2026-09-14)

Da chay THAT gateway front-to-back. Cau hinh env:

- AEGIS_PG_DSN (bat buoc, fail-closed): postgres://aegis:aegis@127.0.0.1:5433/aegis
  (pgvector PG da migrate 10/10; wire audit + approval + budget + runstore).
- AEGIS_NATS_URL, AEGIS_REDIS_ADDR, AEGIS_GATEWAY_HTTP_ADDR (:8443), AEGIS_WORKSPACE_MOUNT.
- DEV AUTH (KHONG dung production): AEGIS_DEV_AUTH=1 -> gateway dung MockProvider.
  Production: set AEGIS_OIDC_ISSUER + AEGIS_OIDC_AUDIENCE (Keycloak/OIDC that), KHONG
  set AEGIS_DEV_AUTH.
- Workflow: pgvector PG + migrate -> healthcheck 5/5 -> start /tmp/gatewayd -> start
  node-daemon (dang ky tunnel, /status nodes=1).

Mint token (dev): dung auth.MockProvider voi key "dev-only-do-not-use-in-prod-32b!",
issuer/aud rong, Principal{ID: agt_*, Kind: agent, Workspaces:[...]}, IssueWithFlags
Flags=["agent.admin.console"]. Bearer token nay goi duoc POST /runs + /status + SSE.

Endpoint da test:
- GET /status (Bearer) -> {"gateway":"up","nats":true,"nodes":1,"redis":true}
- POST /api/v1/runs (Bearer + Idempotency-Key) body {"engine":"deepseek|claude",
  "prompt":..., "workspace_id":..., "budget_usd":...} -> {run_id, status:QUEUED, lane}.
- GET /api/v1/runs/{run_id}/events (Bearer, text/event-stream) = SSE cua run.

Ket qua dieu tap: deepseek va claude(container) deu completed qua SSE qua gateway. Restart
gateway: durable consumer + runstore song sot, fresh dispatch tiep tuc seq (khong replay
tu dau) -> T2 o cap gateway.

## 12. IDP that (Keycloak) - da chay that 2026-09-14

Cau hinh gateway voi OIDC that (KHONG dung AEGIS_DEV_AUTH):

- AEGIS_OIDC_ISSUER=http://localhost:8080/realms/aegis
- AEGIS_OIDC_AUDIENCE=aegis-admin-console
- gatewayd doc 2 env nay va dung KeycloakProvider (khong mock). Truoc day gatewayd
  KHONG doc env OIDC nen khong cau hinh duoc IDP that - da them.

IDP (Keycloak 24, docker):
- docker run -d --name aegis-keycloak -p 8080:8080 KC_BOOTSTRAP_ADMIN_USERNAME=admin
  KC_BOOTSTRAP_ADMIN_PASSWORD=admin KEYCLOAK_ADMIN=admin KEYCLOAK_ADMIN_PASSWORD=admin
  quay.io/keycloak/keycloak:24.0 start-dev
- Realm aegis + client aegis-admin-console (public, directAccessGrants, standardFlow).
- Protocol mappers: aegis_workspaces + aegis_flags (user attribute -> token claim,
  multivalued JSON) + audience aegis-admin-console.
- User: aegis-admin / aegissecret, attribute aegis_workspaces=ws_e2e,
  aegis_flags=agent.admin.console (canh bao: user direct-grant bi Keycloak chan
  "Account is not fully set up" - dung service-account attribute hoac browser flow).
- Lay token phuc vu API/CLI: client_credentials voi service-account cua client,
  da gan attribute tren service-account user.

KeycloakProvider da mo rong: doc aegis_workspaces -> Principal.Workspaces,
aegis_flags -> Principal.Flags, va norm ID "usr_" + subject (strip hyphen) de hop
regex Principal.Validate. Co unit test TestPrincipalFromClaims.

DIEU KHIEN QUA OIDC (da chung minh): /status, POST /api/v1/runs, GET /runs/{id}/events
deu xanh voi token Keycloak that. UI browser: authority chi cau hinh luc build
(tham so ?authority= da bi bo vi ly do bao mat):
  VITE_OIDC_AUTHORITY=http://localhost:8080/realms/aegis pnpm --dir admin-console build:embed
roi build lai gatewayd va mo http://localhost:8443/admin/login
Runs/RunDetail la man hinh dieu khien + xem live event.
Token TTL - OIDC access token 60 phut (truoc 5 phut, de UI khoi bi 401 sau vai phut):

Access token TTL cau hinh tren realm aegis (Keycloak). Khi container aegis-keycloak
bi recreate, realm tro ve mac dinh (5 phut); tai lap bang admin API, vi du:

  ADMIN_TOKEN=$(curl -s -X POST http://localhost:8080/realms/master/protocol/openid-connect/token \
    -d client_id=admin-cli -d username=admin -d password=admin -d grant_type=password \
    | node -e "let s='';process.stdin.on('data',d=>s+=d).on('end',()=>console.log(JSON.parse(s).access_token))")

  curl -s -X PUT http://localhost:8080/admin/realms/aegis \
    -H "Authorization: Bearer $ADMIN_TOKEN" -H "Content-Type: application/json" \
    -d '{"accessTokenLifespan":3600,"accessTokenLifespanForImplicitFlow":3600,"ssoSessionIdleTimeout":3600,"ssoSessionMaxLifespan":36000}'

Verify: mint token moi ro co exp-iat = 3600 giay (60 phut).

Luu y: day la cau hinh runtime cua container dev; de ben vung qua restart, export
realm roi import khi khoi dong lai (hoac cau hinh persistence / realm source).
