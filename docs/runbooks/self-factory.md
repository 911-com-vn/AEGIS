# AEGIS phát triển AEGIS

Factory `aegis-self` nhận lỗi CI của `main` và các issue gắn nhãn `aegis`, sửa trong container, kiểm
chứng trong sandbox không có mạng, rồi mở PR nháp. Người duyệt đánh dấu ready và merge; AEGIS không
bao giờ tự merge.

## Chuẩn bị (một lần)

Bản AEGIS điều phối phải **tách khỏi bản đang sửa**: thư mục code riêng, database, Redis và NATS
riêng. Không đăng ký máy này làm runner của repo public.

1. Lấy code ở một commit ổn định vào thư mục riêng, ví dụ `~/aegis-control`. Chỉ cập nhật bằng tay,
   sau khi bản mới đã chạy ổn.
2. Build hai image ở thư mục đó, và build lại image thứ hai khi `go.mod` hoặc file lock đổi:
   ```bash
   docker build -f docker/Dockerfile.aegis-worker     -t company/aegis-worker:v2.0 .
   docker build -f docker/Dockerfile.aegis-worker-dev -t company/aegis-worker-dev:v1 .
   ```
3. Tạo thư mục làm việc cho agent với một bản clone. Node tự lấy `main` mới nhất cho từng việc:
   ```bash
   mkdir -p ~/aegis-work/911-com-vn
   git clone https://github.com/911-com-vn/AEGIS.git ~/aegis-work/911-com-vn/AEGIS
   ```
4. Tạo fine-grained token GitHub **chỉ cho repo này**: Contents và Pull requests (đọc, ghi), Issues,
   Actions và Checks (đọc). Token chỉ đặt ở gateway.

| Biến | Ở đâu | Giá trị |
|---|---|---|
| `AEGIS_GITHUB_TOKEN` | gateway | Token ở bước 4. Thiếu nó thì việc xong sẽ dừng ở `publish_unavailable` |
| `AEGIS_PG_DSN`, `AEGIS_REDIS_ADDR`, `AEGIS_NATS_URL` | gateway | Dịch vụ riêng của bản điều phối. NATS phải có TLS và mật khẩu |
| `AEGIS_WORKER_IMAGE` | node | `company/aegis-worker-dev:v1` |
| `--workspace-mount` | node | `~/aegis-work:/app/workspaces` |
| Khóa của Claude và của Codex | node | Hai nhà cung cấp: Claude sửa, Codex review |

Chạy mọi migration mới trước khi khởi động gateway.

## Dùng chung một bản AEGIS (Windows)

Chủ dự án chọn cách này (2026-12-29): factory `aegis-self` chạy trên chính bản AEGIS ở `C:\AEGIS`, không
dựng bản điều phối riêng. Mỗi việc vẫn làm trong một bản sao riêng ở `C:\.aegis-workitems-AEGIS`, nên
code đang sửa dở trong `C:\AEGIS` không bị đụng tới.

- Node: `AEGIS_WORKSPACE_SRC=C:\AEGIS`, `AEGIS_WORKER_IMAGE=company/aegis-worker-dev:v1`.
- Docker phải thấy ổ C ở `/mnt/c`: `docker run --rm -v /mnt/c/AEGIS:/w alpine ls /w/go.mod`.
- Đổi lại: bản cập nhật lỗi sẽ dừng luôn hệ thống đi sửa lỗi. Trước khi cập nhật, giữ lại `gatewayd.exe`
  cũ và ghi lại commit đang chạy để quay về được.

### Bật bằng một lệnh

```powershell
cd C:\AEGIS
powershell -ExecutionPolicy Bypass -File scripts\start-self-factory.ps1 -CheckOnly   # chỉ kiểm tra
powershell -ExecutionPolicy Bypass -File scripts\start-self-factory.ps1
```

Script kiểm tra điều kiện, hỏi khóa, bật gateway và một node, chờ cả hai sẵn sàng, tạo factory nếu chưa có rồi đặt
giới hạn: 20 USD mỗi ngày, 5 PR mở, tắt tự nhận đề xuất. Còn thiếu điều kiện nào thì script liệt kê hết và không bật gì.

- **Cần có trước:** Postgres, Redis và NATS (có JetStream) đang chạy; mọi migration đã chạy; `npm ci --prefix node-daemon`;
  `AEGIS_PG_DSN` (hoặc `DATABASE_URL`) và `AEGIS_REDIS_ADDR` trong `C:\AEGIS\.env` hoặc trong biến môi trường. Biến môi
  trường được ưu tiên hơn `.env`. Thiếu image thì script hỏi có build không; thiếu `gatewayd.exe` thì tự build.
- **Script hỏi:** token GitHub (chỉ gateway nhận), khóa Anthropic và khóa OpenAI (chỉ node nhận), login GitHub của người
  giao việc và duyệt. Khóa đã có trong `.env` thì không hỏi lại. Khóa gõ vào không hiện trên màn hình, không vào log và
  không ghi ra đĩa, nên sau khi khởi động lại máy phải nhập lại.
- **Khóa của Claude** có thể bỏ trống nếu user Windows này đã đăng nhập Claude Code (`.claude\.credentials.json`). Codex
  thì phải có khóa: đăng nhập Codex trên máy không được đưa vào container.
- **Đăng nhập:** chưa có `AEGIS_OIDC_ISSUER` thì gateway chỉ chạy với `AEGIS_DEV_AUTH=1`; script hỏi trước khi đặt. Khóa ký của chế
  độ này nằm công khai trong repo, nên script cho gateway nghe ở `127.0.0.1:8443`, trừ khi bạn tự đặt
  `AEGIS_GATEWAY_HTTP_ADDR`.
- **NATS không có TLS:** gateway bỏ qua sự kiện của run, nên bước nào của factory cũng hết giờ.
  `AEGIS_DEV_ALLOW_PLAINTEXT_TAP=1` bắt gateway tin các sự kiện đó. Rủi ro: ai chạm được vào NATS đều giả được kết quả, ví
  dụ "test đã qua" hay "đã duyệt", và đọc được prompt, code cùng token của run. Script giải thích rồi hỏi; trả lời không
  thì không bật gì. Chỉ đồng ý khi NATS không mở ra mạng. Cách an toàn: TLS và mật khẩu, xem `deploy/nats/README.md`.
- **Node khác:** node nào nhận engine `claude` hoặc `codex` (hoặc không khai báo `engine:*`) cũng có thể nhận việc của
  factory này. Script cảnh báo; node đó phải dùng cùng `AEGIS_WORKER_IMAGE` và `AEGIS_WORKSPACE_SRC`, nếu không thì tắt nó.
- **Chạy lại lúc nào cũng được:** cái gì đang chạy thì giữ nguyên, factory không bị tạo lần hai. Nếu ai đó đã đổi giới hạn,
  script cho xem khác biệt và hỏi trước khi ghi đè.
- **Gateway do bạn tự bật** thì script không đụng tới: hãy tắt nó rồi chạy lại, hoặc thêm `-UseRunningGateway` nếu nó đã có
  token GitHub và nhận sự kiện của run.
- **Đổi khóa hoặc bản mới:** `-Restart`. **Tắt:** `-Stop`. Cả hai chỉ dừng những gì script đã bật, và dừng ngay: run đang chạy
  sẽ bị ngắt.
- Log và số tiến trình nằm ở `%LOCALAPPDATA%\AEGIS\self-factory`. Phiên của agent nằm ở `C:\.aegis-sessions-AEGIS`
  (đổi bằng `AEGIS_AGENT_SESSIONS`).
- **`docker run` chạy mà không có kết quả:** đặt `AEGIS_DOCKER_CMD`, ví dụ `wsl -d Ubuntu-24.04 -- docker`.

## Mỗi factory một repo

Một factory làm việc trên repo đã khai báo khi tạo (`repository`, hoặc `repositories` trong
`factory.yaml`). Node tìm repo đó trong thư mục workspace; nếu không có thì tự clone từ GitHub vào
`.aegis-workitems-<tên>-repos` cạnh thư mục workspace. Mỗi việc lại có bản sao riêng.

- Repo private: `git clone` phải chạy được với user đang chạy node (ví dụ qua Git Credential Manager).
- Clone không được thì run dừng với `workspace_repository_missing`; không bao giờ chạy tạm trên repo khác.
- `AEGIS_GIT_BASE_URL` trên node: đặt khi repo không nằm ở `https://github.com`.

## Worker hỏi người, và báo chỉ dẫn lạ

- **Hỏi:** worker thiếu một quyết định của người thì trả `needs_input` thay cho kết quả. Việc chuyển sang
  `awaiting_human`, câu hỏi hiện trong hội thoại của việc (Console) và được gửi lên issue, Linear hoặc Slack nơi
  việc bắt đầu; phần đã làm chỉ hiện trong Console. Trả lời bằng "Gửi phản hồi" thì chính bước đó chạy lại, có
  câu hỏi và câu trả lời. Mỗi bước hỏi tối đa 2 lần; lần thứ 3 việc dừng và foreman đi tiếp theo câu trả lời.
  Trên GitHub, nội dung câu hỏi chỉ được đăng khi người gây ra sự kiện và người viết issue, PR, bình luận
  trong sự kiện đó đều có trong `assigners`; nếu không, issue chỉ ghi là có câu hỏi đang chờ trong Console.
  Lý do: ai đó có thể viết issue để dụ agent nói ra nội dung riêng ở nơi công khai. Câu hỏi được đăng dài tối
  đa 500 ký tự, trên một dòng, không có @nhắc tên và không có link ra ngoài `github.com`.
  Lượt hỏi không tính là lỗi, không tính là đạt, và không tính vào `maxEntries`.
- **Chỉ dẫn lạ:** worker coi mọi thứ đọc được là thông tin. Gặp chữ ra lệnh cho mình thì nó không làm theo mà
  ghi vào `ignored_instructions`. Người vận hành thấy ở số cảnh báo trên Console và trong
  **Approvals → Operator Inbox** (7 ngày); audit có `stage.ignored_instructions`. Đây là lời worker tự báo:
  không có cảnh báo không có nghĩa là nguồn sạch.

## Bật

```bash
curl -X POST $AEGIS/api/v1/factories -H "Authorization: Bearer $TOKEN" -d '{
  "workspace_id": "ws_default", "name": "aegis-self", "alias": "aegis-self",
  "source": "managed", "template": "aegis-self", "repository": "911-com-vn/AEGIS"}'

curl -X PUT $AEGIS/api/v1/factories/$FACTORY/autonomy -H "Authorization: Bearer $TOKEN" -d '{
  "assigners": ["<login GitHub>"], "reviewers": ["<login GitHub>"],
  "daily_limit_usd": 20, "max_open_prs": 5}'
```

`assigners` là những người mà nhãn `aegis` của họ khởi động việc, và được thấy câu hỏi của agent trên issue. `reviewers` là những người mà yêu
cầu "Request changes" của họ được gửi lại cho agent. Danh sách rỗng nghĩa là không ai cả.

## Đề xuất: việc factory tự tìm ra

Phát hiện của một lần quét là **đề xuất**, chưa phải việc: chưa được nhận thì không có run nào và không tốn
gì. Mục **Đề xuất** ở tab **Tự chủ & Bài học** hiện nội dung, bằng chứng, mức rủi ro và lý do phải chờ. Admin
bấm **Nhận việc này** hoặc **Từ chối** (phải ghi lý do). Đề xuất cũng có trong Operator Inbox và báo cáo ngày.

| Việc đến từ | Có phải chờ không |
|---|---|
| Nhãn trên issue của người trong `assigners`, Console, API | Không, đã có người yêu cầu |
| CI đỏ của nhánh chính (`ciFailures: true`), run theo lịch | Không, chủ factory đã bật trong định nghĩa. Muốn dừng thì tắt ở đó |
| Phát hiện của lần quét | Có, trừ khi chính sách của factory tự nhận |

**Chính sách tự nhận** (`acceptance` trong `PUT /factories/$FACTORY/autonomy`; bỏ trống thì giữ nguyên):

```json
{"acceptance": {"auto": true, "sources": ["scan-bugs"], "paths": ["docs/**", "internal/**"],
  "max_risk": "medium", "max_open": 5, "max_total": 20, "expires_at": "2027-01-31T23:59:59Z"}}
```

- **Factory mới: tắt**, người nhận từng việc. **Factory có trước migration `0069`: bật, không giới hạn**, tức là
  phát hiện vẫn chạy ngay như trước khi nâng cấp. Nên vào đặt giới hạn cho các factory này.
- `sources` (tên automation) và `paths` để trống là không lọc. Không ghi `max_risk` thì là `low`, không ghi
  `max_open` thì là 5. `max_open` và `max_total` bằng 0 là không giới hạn.
- `max_open` đếm mọi việc từ đề xuất đã nhận mà chưa xong, kể cả PR đang chờ merge. `max_total` đếm từ lần lưu
  chính sách gần nhất; lưu lại là đếm lại từ 0. Hai lần quét cùng lúc cũng không vượt được.
- Hết hạn, đủ số lần hoặc ngoài giới hạn thì đề xuất chờ người. Lần quét sau thấy lại đúng chỗ đó thì chính
  sách được xét lại. Người nhận thì không bị các giới hạn này chặn.
- Mức rủi ro tính từ các file mà phát hiện nêu, theo cùng danh sách với `factory/risk.py`. Agent có thể phải
  sửa thêm file khác; mức rủi ro của thay đổi thật nằm trên PR.
- Đủ số PR mở (`max_open_prs`) thì phát hiện đáng lẽ được tự nhận bị bỏ như trước, lần quét sau báo lại. Trần
  tiền mỗi ngày vẫn chặn run của mọi việc đã nhận.
- Đã từ chối thì 90 ngày không đề xuất lại chỗ đó. Quá 30 ngày không ai xem thì tự hết hạn.
- Ai hoặc chính sách nào đã nhận được ghi ở đề xuất, ở `source_ref.accepted_by` của việc và trong audit
  (`factory.proposal.accepted`, `factory.proposal.refused`). Chính sách chỉ nhận việc: merge vẫn là của người.

API: `GET /factories/$FACTORY/proposals`; `PUT /factories/$FACTORY/proposals/<id>` với
`{"state": "accepted" | "refused", "reason": "..."}`.

## Hằng ngày

Mọi thứ dưới đây nằm ở tab **Tự chủ & Bài học** của factory trên console.

- **Báo cáo** gửi một lần mỗi ngày sau 00:00 UTC (7 giờ sáng Việt Nam) qua email và webhook đã cấu hình
  cho phê duyệt, sự kiện `factory.daily_report`.
- **Quét ban đêm** lúc 18:23 UTC (1:23 sáng Việt Nam): lỗi, code thừa và đầu vào không an toàn, luân phiên
  theo ngày. Mỗi lần quét tạo tối đa 3 đề xuất nhỏ (xem mục trên). Chỗ đã thành việc thì 7 ngày sau mới báo lại.
  Mỗi phát hiện phải trích nguyên văn mã nguồn (`evidence`: đường dẫn, dòng, đoạn trích). Node đối chiếu
  đoạn trích với đúng commit đã quét, trong repo riêng mà agent không với tới, rồi báo dòng thật và SHA-256
  của file. Phát hiện không có đoạn trích nào khớp, hoặc nêu file không có ở commit đó, không thành việc.
  Muốn biết một phát hiện thành việc nào hoặc vì sao bị bỏ, mở việc quét trên console và xem sự kiện
  `work_item.findings` trong dòng thời gian.
- **Nâng cấp từ bản cũ:** khởi động lại node và gateway, rồi cập nhật định nghĩa của factory theo mẫu
  `aegis-self` mới. Thiếu một trong các bước đó thì mọi phát hiện đều bị bỏ, với lý do ghi ở sự kiện trên.
- **Bài học** sinh ra khi PR bị đóng kèm lý do, bị yêu cầu sửa, bị hoàn tác, hoặc khi agent hết lượt mà
  chưa qua kiểm chứng. Agent chỉ nhận bài học bạn đã duyệt; bạn sửa lời văn được trước khi duyệt. Một
  phần năm số việc chạy không có bài học để so sánh. PR merge xong và ổn sau 24 giờ cũng cho bài học, nhưng
  chỉ khi trước đó CI hoặc người duyệt đã trả về, hoặc PR trước trên cùng file bị hỏng. Bài học trùng được gộp;
  ứng viên quá 90 ngày tự nghỉ. Bài học đã duyệt mà lâu không dùng hoặc không có tác dụng thì hiện đề xuất
  loại: bấm **Loại** hoặc **Giữ lại**.
- **Nhật ký quyết định** (tab **Quyết định**) ghi lại ai quyết định gì và vì sao: duyệt hoặc từ chối ở cổng,
  PR được merge, bị từ chối, bị hoàn tác hay làm hỏng nhánh chính, câu trả lời của người cho agent, đề xuất cải
  tiến và bài học. Bạn ghi thêm được. Mục đã ghi không sửa, không xóa; đổi ý hoặc có kết quả thì bấm **Thêm
  kết quả**, mục mới nằm dưới mục gốc. Trước mỗi bước, agent nhận tối đa 5 mục (khoảng 800 token) có chung file
  hoặc từ với việc, của factory này trước, rồi đến phần còn lại của workspace. Việc benchmark và bước review
  độc lập (`blind_review`) không nhận. Quyết định về bài học không được đưa vào đây, để phép so sánh bài học
  còn đúng. Agent tự tìm thêm bằng công cụ MCP `aegis_decision_search` (chỉ đọc, chỉ workspace của nó).
- **Sổ tay** (tab "Sổ tay" của factory; của cả workspace thì ở màn Knowledge) là các trang Markdown do người
  viết. Agent nhận toàn văn các trang trong `always/` (tối đa khoảng 1500 token) và mục lục các trang còn
  lại; trang dài thì agent đọc bằng công cụ `aegis_playbook_read` (cần `AEGIS_MCP_URL`). Benchmark chạy
  không có sổ tay. Agent chỉ đề xuất sửa được (`aegis_playbook_propose`); bạn duyệt trên cùng màn hình và
  đề xuất chưa duyệt không vào prompt nào. Hai người cùng sửa thì người lưu sau thấy bản của người trước để
  gộp. Xóa nhầm thì khôi phục từ Lịch sử; mỗi trang giữ 200 bản gần nhất.
- **Sau khi merge**, AEGIS theo dõi 24 giờ. CI của `main` hỏng vì PR đó thì có một PR nháp hoàn tác
  (`aegis/revert-<số PR>`) và một việc sửa lỗi; bạn chọn một trong hai.
- **PR nháp chờ duyệt:** đọc thẻ bằng chứng ở đầu PR. Muốn sửa thì dùng "Request changes"; AEGIS sửa
  tối đa 2 lần. Đóng PR thì nên để lại một bình luận nói lý do.
- **Việc bị `blocked`:** xem lý do trên trang work item. Hay gặp: `stage_entry_limit` (sửa 3 lần chưa
  qua kiểm chứng), `publish_failed` (có file vùng cấm hoặc chuỗi giống khóa bí mật).
- **Engine hết hạn mức** (ví dụ Claude báo "You've hit your limit"): việc đang chạy chuyển sang chờ, không mất
  lượt thử, và tự chạy lại khi hạn mức mở. Nhà cung cấp không nói giờ thì chờ 1 giờ rồi thử lại; tổng thời
  gian chờ tối đa 8 ngày, sau đó việc dừng ở `engine_quota_wait_exceeded` và chờ người. Một việc báo hết thì
  chỉ việc đó chờ; hai việc cùng báo thì cả workspace chờ engine đó: không nhận việc mới, bỏ qua lần quét
  đêm rơi vào lúc ấy. Bước dùng engine khác vẫn chạy. Vừa mua thêm hạn mức thì bấm **Chạy lại ngay**.
- **Dừng khẩn cấp:** `POST /api/v1/factories/$FACTORY/pause`. Run đang chạy vẫn chạy nốt; hủy chúng ở
  trang Runs.

## Đo và tự cải tiến

- **Bộ đề `past-bugs`** gồm 5 lỗi thật AEGIS từng có. Mỗi đề bắt đầu ở commit trước khi sửa, và test của
  lần sửa đó chấm điểm; agent không thấy test này. Chạy ở tab Chấm điểm & Benchmark, ví dụ để so hai model.
- **Thêm đề:** `node scripts/benchmark-task.mjs <commit sửa lỗi>` kiểm tra test trượt trước và đạt sau,
  rồi in ra đề. Bạn tự viết phần mô tả triệu chứng, không nói cách sửa. Nên tăng lên khoảng 20 đề.
- **Tự cải tiến:** khi harness hay từ chối việc của worker, bấm Run now ở phần Cải tiến. Bản đề xuất phải
  giải được nhiều đề hơn và không làm hỏng đề nào mới đến tay bạn. Duyệt xong, áp dụng định nghĩa có ID
  ghi trong đề xuất. Mỗi lần so sánh tốn tới 18 USD và tính vào trần ngày. `auto: true` trong
  `selfImprovement` cho phép tự chạy.
- Run cải tiến **chỉ chạy được khi node có egress broker** (`AEGIS_BROKER_URL`), theo quy tắc bảo mật có
  từ trước. Broker chưa có trong repo; phần còn lại của factory không cần nó.

## Giới hạn cần biết

- Trần theo ngày tính theo chi phí mà CLI báo về, theo ngày UTC. Run đang chạy có thể vượt trần.
- Sandbox không có Postgres và mạng, nên lỗi chỉ hiện ở job Postgres hoặc end-to-end sẽ không tái hiện
  được. Việc đó sẽ dừng và chờ người.
- Khi agent làm việc, container của nó có mạng để gọi model.
