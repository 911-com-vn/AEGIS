# AEGIS: Tài liệu yêu cầu sản phẩm (PRD)

| | |
|---|---|
| **Ngày đối chiếu code** | 2026-12-25 |
| **Commit đối chiếu** | `72085d2` (nhánh `main`), cộng đợt 0 của kế hoạch sửa factory (PR #5) cho các mục F17 và CI |
| **Trạng thái** | Bản nháp, chờ chủ sản phẩm duyệt |
| **Chủ sản phẩm** | _Cần điền_ |

Tài liệu này mô tả AEGIS cần làm gì và **hiện đã làm được đến đâu**. Phần mục tiêu
lấy từ tài liệu kiến trúc và định hướng có sẵn. Phần trạng thái lấy từ việc đọc code,
không lấy từ tài liệu tiến độ. Chỗ ghi _Cần điền_ là thông tin repo không có.

**Cách đọc trạng thái**

| Ký hiệu | Nghĩa |
|---|---|
| ✅ Đã nối | Gateway hoặc node gọi tới code này khi chạy bình thường. Không có nghĩa là đã kiểm chứng ở production. |
| 🟡 Một phần | Dùng được nhưng thiếu một phần đáng kể, ghi rõ ở cột bên cạnh. |
| 🔌 Chưa nối | Có code, thường có cả test, nhưng không chương trình nào gọi tới. Người dùng chưa dùng được. |
| ⬜ Chưa có | Chưa có code. |

---

## 1. Tóm tắt

AEGIS là hạ tầng dùng chung để doanh nghiệp giao việc cho AI agent, theo dõi chúng và
giữ quyền kiểm soát khi chúng chạm vào thứ quan trọng. AEGIS không thay thế các agent
có sẵn như Claude Code hay Codex, mà điều phối và quản trị chúng.

**Đến nay:**

- Vòng lõi đã nối: giao việc, xếp hàng, chạy trên node, xem trực tiếp, xin duyệt, ghi nhật ký.
- Software Factory nhận yêu cầu và chạy theo quy trình được, nhưng vòng đánh giá và tự cải tiến còn đứt đoạn.
- **Hai khoảng trống ảnh hưởng tới lời hứa "giữ quyền kiểm soát":**
  1. Trần chi phí không chặn run thường, chỉ chặn work item.
  2. Không có số đo SLO nào được phát ra, nên dashboard và cảnh báo hiện không có dữ liệu.

## 2. Vấn đề và mục tiêu

### Vấn đề

Khi nhiều phòng ban cùng dùng AI agent, doanh nghiệp khó biết agent nào đang làm gì,
do ai giao, tốn bao nhiêu, và khó chặn kịp trước một thao tác nguy hiểm.

### Mục tiêu

1. **Giao việc cho nhiều loại agent qua một cổng chung**, bằng giao diện web, API hoặc MCP.
2. **Con người quyết định các thao tác rủi ro.** Agent không bao giờ được duyệt.
3. **Mọi hành động truy ngược được về một người**, qua nhật ký phát hiện được nếu bị sửa.
4. **Kiểm soát chi phí** theo task, phòng ban và thành viên.
5. **Biến yêu cầu thành thay đổi phần mềm** theo quy trình khai báo sẵn, có cổng duyệt và đánh giá chất lượng (Software Factory), tương thích Open Factory Spec.

### Quy mô mục tiêu

10.000–50.000 nhân viên, 3–20 node. Triển khai ở mức L2: cài được cho một tổ chức khác.
Chưa có kết quả đo nào trong repo chứng minh mức này.

### Ngoài phạm vi v1

- Tự phân rã công việc phức tạp thành nhiều agent
- Fine-tune mô hình
- Thay thế CI/CD hiện có
- Chợ agent của bên thứ ba
- Dịch vụ SaaS nhiều khách hàng (mức L3)

## 3. Người dùng

| Nhóm | Nhu cầu chính | Đáp ứng hiện tại |
|---|---|---|
| Lập trình viên, QA, tech lead | Giao việc code, xem tiến độ, nhận PR | 🟡 Chạy và hủy agent được; vòng đánh giá của factory còn đứt đoạn |
| Kế toán, nhân sự, trưởng nhóm bán hàng, điều phối | Hỏi đáp và thao tác nhanh trên dữ liệu nội bộ | ⬜ `cmd/opsrunner` còn trống, chưa có nguồn dữ liệu nghiệp vụ |
| Người duyệt | Thấy yêu cầu chờ duyệt và quyết định nhanh | 🟡 Duyệt trên console được; kênh thông báo còn hạn chế |
| Quản trị viên | Quản lý node, quyền, nhật ký, sự cố | 🟡 Có đủ màn hình; một phần dữ liệu mất khi khởi động lại |
| Agent điều phối | Giao việc cho agent khác qua MCP | 🟡 Giao việc, chờ, dừng và xem run chạy thật; run con luôn gắn với run cha và sâu tối đa 3 cấp. Cần đặt `AEGIS_MCP_URL` |

## 4. Tính năng và trạng thái

### 4.1. Giao việc và theo dõi run

| Yêu cầu | Trạng thái | Ghi chú |
|---|---|---|
| Tạo run, chọn engine, model, session, nhãn node | ✅ | `POST /api/v1/runs` |
| Danh sách, tìm kiếm, chi tiết run | ✅ | Giới hạn theo workspace |
| Xem trực tiếp, nối lại khi mất mạng | ✅ | SSE, hỗ trợ `Last-Event-ID`; nối lại được qua gateway khác nhờ Redis Stream |
| Phân làn nhanh / nghiệp vụ / chậm | ✅ | Phân loại bằng từ khóa, không dùng LLM |
| Chia hàng đợi công bằng giữa phòng ban | ✅ | `AEGIS_FAIRSHARE_DEPTS`, `AEGIS_FAIRSHARE_WEIGHTS` |
| Gửi chỉ dẫn khi run đang chạy | 🟡 | Chỉ engine ACP có hỗ trợ steering |
| Xếp hàng tin nhắn tiếp theo (follow-up) | ✅ | Xử lý mỗi 5 giây |
| Hủy run, task hoặc work item | ✅ | Node dừng agent hoặc container; run còn trong hàng đợi không được gửi đi. Hủy một run cũng hủy mọi run mà agent của nó đã giao. Node mất kết nối NATS đúng lúc hủy sẽ đọc lại lệnh khi nối lại; gateway cũng gửi lại nếu run đã hủy vẫn báo hoạt động |
| Chờ kết quả (`/await`), ngắt (`/interrupt`) | ✅ | Chờ tối đa 10 phút. Ngắt gửi SIGINT đến agent (ACP: `session/cancel`) và chỉ báo thành công khi node xác nhận; run kết thúc ở `FAILED` với lỗi `interrupted` |

### 4.2. Engine và cô lập

| Yêu cầu | Trạng thái | Ghi chú |
|---|---|---|
| Claude Code, Codex | ✅ | Chạy trong container worker |
| Antigravity (`agy`), QoderCLI | ✅ | Chạy thẳng trên máy node, không có container |
| Các agent nói giao thức ACP, gồm OpenCode | ✅ | Xin quyền giữa chừng được, từ chối nếu không có phản hồi |
| DeepSeek | ✅ | Gọi API trực tiếp |
| Che secret trong log và sự kiện | ✅ | Áp dụng trước khi rời node |
| Không tự hạ mức cô lập | ✅ | Node thiếu mức yêu cầu thì từ chối run |
| Chặn hoặc sửa lệnh qua proxy | 🔌 | Proxy có code nhưng không được khởi động; các engine đó chạy ở chế độ chỉ quan sát |
| Egress broker (agent không giữ khóa API thật) | 🟡 | Node hỗ trợ, nhưng broker là dịch vụ ngoài, không có trong repo |

### 4.3. Duyệt và kiểm soát rủi ro

| Yêu cầu | Trạng thái | Ghi chú |
|---|---|---|
| Duyệt, từ chối trên console và CLI | ✅ | Agent không được duyệt, không tự duyệt cho mình |
| Leo thang 1h → 4h → 24h rồi tự từ chối | ✅ | Từ chối sẽ dừng run liên quan |
| Tự động duyệt việc rủi ro thấp | ✅ | Chỉ dưới mức `write.shared`; agent không đặt được chính sách |
| Hệ thống ngoài quyết định qua webhook ký HMAC | ✅ | Mặc định đóng và chỉ được từ chối; chỉ loại approval được khai. Cổng factory gửi thông báo; mới thử với hệ thống giả |
| Chính sách quyền cho công cụ MCP | ✅ | Mặc định chỉ công cụ đọc và `aegis_playbook_propose` (chỉ lưu đề xuất) chạy ngay, còn lại phải duyệt; đổi bằng `AEGIS_PERMISSIONS_PATH` |
| Đọc lại kết quả dài và sự kiện gốc | ✅ | Kết quả công cụ MCP trên 20.000 ký tự được giữ trọn trong Postgres (8 MB mỗi kết quả, 200 MB mỗi run, 7 ngày); `aegis_read_result`, `aegis_search_result`, `aegis_search_history` chỉ đọc việc của chính run đó, review mù không dùng được cái cuối |
| Báo qua email | 🟡 | Cần `AEGIS_SMTP_URL`; người nhận đang cố định là `approver@aegis.local` |
| Báo qua webhook | 🟡 | Chỉ bật khi có `aegis_routing.yaml` |
| Nhận quyết định duyệt qua webhook | 🔌 | Bị lớp đăng nhập chặn (401) và chưa gắn bộ xử lý |
| Capability token (quyền thu hẹp dần khi ủy quyền) | 🔌 | Có thư viện, chưa dùng trong luồng giao việc |

### 4.4. Nhật ký và chi phí

| Yêu cầu | Trạng thái | Ghi chú |
|---|---|---|
| Nhật ký nối chuỗi băm, kiểm tra được | ✅ | Cần Postgres; CLI có lệnh `audit verify` |
| Ghi chi phí model và thời gian chạy theo task | ✅ | Ghi nhận khi run kết thúc |
| Chặn khi vượt trần: work item | ✅ | Kiểm tra trước mỗi lần chạy |
| Chặn khi vượt trần: run thường | 🔌 | Vượt trần chỉ ghi log, lần giao việc sau vẫn được nhận |
| Hạn mức chi theo thành viên | 🔌 | Đặt và xem được qua API, nhưng không nơi nào kiểm tra khi chạy |

### 4.5. Tri thức

| Yêu cầu | Trạng thái | Ghi chú |
|---|---|---|
| Tra tri thức trước khi giao việc | 🟡 | Có gọi với hạn 150–400 ms, lỗi thì bỏ qua; dùng embedding dạng băm, không hiểu ngữ nghĩa |
| Nạp tri thức | 🔌 | Không nơi nào gọi, nên kho trống trừ khi nạp thẳng vào cơ sở dữ liệu |
| Sổ tay Markdown có phiên bản, của workspace và factory | ✅ | Vào prompt của mọi bước, trừ benchmark. Người sửa, agent chỉ đề xuất. Kho bộ nhớ không nhận mục `playbook` mới; mục cũ vẫn đọc được |
| Ghi nhớ riêng của từng người | ✅ | Chỉ vào prompt của run do chính họ khởi động; admin cũng không đọc được. Không vào run của factory hay run có `session_id` |
| Ghi nhớ chung của workspace và factory | ✅ | Admin duyệt rồi agent mới nhận. Xem [sáu kho học](superpowers/specs/2026-12-29-aegis-learning-stores.md) |
| Dọn trí nhớ | ✅ | Chạy cùng lịch dọn dữ liệu: gộp mục trùng, cho nghỉ mục cũ. Mục người đã duyệt thì chỉ đề xuất. `knowledge_records` chưa được dọn |

### 4.6. Software Factory (F15–F20)

| Yêu cầu | Trạng thái | Ghi chú |
|---|---|---|
| F15: Định nghĩa factory có phiên bản, bất biến | ✅ | `imports` / `extends` chưa hỗ trợ |
| F16: Work item đi qua các bước và cổng duyệt | 🟡 | Rẽ nhánh, cổng có `when`, nhóm lồng nhau và từ chối duyệt đã sửa, đã chạy trọn vòng với agent giả. Bước lỗi được chạy lại tối đa 2 lần, quá giờ thì agent bị dừng. Mỗi work item làm trên bản clone riêng của repo đã có trên node; `networkPolicy` chưa được áp dụng. Cổng khai trên một nhóm bước được mở khi nhóm xong; chưa thử với agent thật; xem [kế hoạch sửa](superpowers/plans/2026-12-25-aegis-factory-remediation.md). Rẽ nhánh được theo `outputs` của bước mà không gọi foreman. Các bước của một work item chạy trên cùng một node. Worker hỏi được người (`needs_input`, tối đa 2 lần mỗi bước) và báo chỉ dẫn lạ gặp trong dữ liệu (`ignored_instructions`), mới thử với agent giả |
| Tạo factory từ bảy mẫu và chạy thử không tốn tiền | 🟡 | Có API; console chưa có. Mẫu mới chạy với agent giả |
| F17: Worker theo vai trò, chọn model theo bậc | 🟡 | Run mặc định đã tới được node; bậc `gvisor`/`microvm` cần node khai báo nhãn tương ứng. Chưa kiểm chứng việc chọn model theo bậc |
| F18: Chấm điểm tự động và thủ công, LLM judge | ✅ | Run kết thúc thì tự chấm. Cần cấu hình `AEGIS_EVAL_JUDGE_ROUTES`; chưa thử judge thật |
| F18: Benchmark | 🟡 | Mỗi lần thử là một work item, checkout đúng `startingRepoRefs`, chấm bằng test ẩn (`x-aegis.hiddenTests`) hoặc judge. Chỉ đổi được model giữa các cấu hình |
| F19: Nhận việc từ GitHub, Linear, Slack | ✅ | Có kiểm tra chữ ký |
| F19: Chạy theo lịch cron | ✅ | Khóa Redis chống chạy trùng |
| F19: Trả lời ngược về nơi gửi | 🟡 | Trả lời khi nhận việc, xong bước, cần duyệt, cần hỏi và kết thúc. Cần token của GitHub/Linear/Slack; mới thử với GitHub giả |
| F20: Hạn mức chi tiêu theo thành viên | 🟡 | Chặn run của factory khi chạm trần. Chỉ tính run có báo chi phí; việc từ webhook, lịch và quét tính cho tài khoản dịch vụ mà automation hoặc factory chỉ định, chưa chỉ định thì tính chung cho người dùng hệ thống. Run mà tài khoản dịch vụ tự gọi cũng được tính và chặn |
| F20: Số liệu factory | ✅ | |
| F20: Lưu artifact | 🟡 | Chỉ lưu trên đĩa gateway, chưa có S3 |
| Việc factory tự tìm ra khi quét | ✅ | Là đề xuất, chờ người nhận hoặc được nhận theo chính sách có giới hạn (nguồn, vùng file, rủi ro, số việc, hạn dùng). Factory mới mặc định chờ người; merge luôn là của người |
| F20: Tự cải tiến | 🟡 | Đề xuất được đo trên benchmark với test ẩn trước khi tới người duyệt; tự chạy khi `auto: true`; mở PR nháp nếu định nghĩa nằm trong Git. Cần egress broker; mới thử với agent giả |
| F20: Nhật ký quyết định | ✅ | Ghi tự động khi duyệt, merge, từ chối hoặc hoàn tác PR, trả lời agent, quyết đề xuất và bài học; không sửa, xóa được. Xem và ghi thêm ở tab Quyết định; agent nhận tối đa 5 mục liên quan |
| F17: Phát lại phiên và nén hội thoại | ✅ | Không nối lại được phiên của engine thì agent nhận bản phát lại có trần của các run trước cùng phiên (trừ blind review). Riêng deepseek: hội thoại quá dài được tóm tắt, tràn ngữ cảnh thì nén và thử lại một lần |

### 4.7. Ứng dụng workspace (F21)

| Yêu cầu | Trạng thái | Ghi chú |
|---|---|---|
| Kết nối, bảng dữ liệu động, nhập CSV, sao lưu | ✅ | Sao lưu lưu trên đĩa gateway |
| Trường dữ liệu do AI điền | 🔌 | Chưa gắn bộ chạy AI |
| Webhook gửi ra ngoài | 🔌 | Đăng ký được, nhưng không có tiến trình gửi |
| Quét bảo mật | 🟡 | Khởi chạy được, nhưng không nơi nào ghi kết quả về |
| Xem trước ứng dụng | 🟡 | Có proxy, chưa kiểm chứng đầu cuối |
| Chế độ agent (lập kế hoạch, chỉ đọc...) | 🔌 | Chỉ là thư viện |

### 4.8. Quản trị và tích hợp

| Yêu cầu | Trạng thái | Ghi chú |
|---|---|---|
| Đăng nhập OIDC | ✅ | Bắt buộc, trừ khi bật `AEGIS_DEV_AUTH=1` |
| Console tiếng Việt và tiếng Anh | 🟡 | Bản dịch chưa đủ |
| Quản lý node | ✅ | Kết nối phải có `AEGIS_NODE_TOKEN` |
| Quản lý người dùng, workspace | 🟡 | Lưu trong bộ nhớ, chỉ hiện người đã gọi API; khóa tài khoản chỉ được lưu khi gateway tắt bình thường, và chưa có chức năng mở khóa |
| Công cụ MCP cho factory, work item, bảng dữ liệu | ✅ | Cần Postgres |
| 5 công cụ MCP lõi (`aegis_dispatch`, `aegis_await`, `aegis_cancel`, `aegis_get_run`, `aegis_list_runs`) | ✅ | `aegis_dispatch` và `aegis_cancel` mặc định phải có người duyệt. Câu trả lời của run mất khi gateway khởi động lại |
| Bộ cài cho tổ chức khác (L2) | 🟡 | Có playbook Ansible cho node; chưa có bộ cài gateway |

## 5. Phân quyền

| Đối tượng | Được làm | Không được làm |
|---|---|---|
| Người dùng | Xem và điều khiển run, task, approval trong workspace của mình | Thấy dữ liệu workspace khác (hệ thống trả lời như không tồn tại) |
| Quản trị viên (cờ `agent.admin.console`) | Xem, điều khiển run ở mọi workspace; vận hành; quản lý MCP server | Duyệt approval ở workspace mình không phải thành viên |
| Agent | Giao việc trong phạm vi được cấp | Duyệt approval, đặt chính sách tự động duyệt |
| Node | Kết nối bằng token dùng chung | Kết nối khi thiếu hoặc sai token |

Không ai được tự duyệt yêu cầu của chính mình hoặc tự bật tự động duyệt cho mình.
Run không ghi workspace được tính là thuộc `ws_default`.

## 6. Yêu cầu phi chức năng

### Chỉ tiêu dịch vụ

Đây là **mục tiêu**, chưa phải kết quả đo. Gateway chưa phát ra số đo `aegis_*` nào,
nên `deploy/grafana/aegis-slo.json` và `deploy/prometheus/alerts.yaml` chưa có dữ liệu.

| Chỉ tiêu | Mục tiêu |
|---|---|
| Làn nhanh, p95 | < 5 giây |
| Làn nghiệp vụ, p95 | < 8 giây |
| Làn chậm, p95 | < 20 phút |
| Nhận việc, p95 | < 500 ms |
| Token đầu tiên, p95 | < 2 giây |
| Tra tri thức, p95 | < 150 ms |
| Quyết định duyệt, p50 | < 5 phút |
| Run mồ côi | < 1% |

### Nguyên tắc bắt buộc

- Phần phụ trợ hỏng thì hệ thống vẫn chạy; phần kiểm soát rủi ro hỏng thì từ chối.
- Tri thức không bao giờ làm chậm hoặc chặn việc giao việc.
- Lõi không chứa thông tin riêng của một công ty.
- Không sửa migration đã phát hành.

### Điều kiện triển khai

| Thành phần | Khi thiếu |
|---|---|
| Postgres có pgvector | Mất nhật ký, chi phí và lưu trữ approval; Software Factory và F21 không bật |
| Redis và NATS JetStream | Không giao được việc cho node |
| OIDC | Gateway không khởi động (trừ chế độ dev) |
| `AEGIS_NODE_TOKEN` | Mọi node bị từ chối (trừ node cùng máy ở chế độ dev) |
| Chứng chỉ TLS | Gateway chạy HTTP thường |

Khi nâng cấp, đặt `AEGIS_NODE_TOKEN` trên các node trước rồi mới tới gateway.
Chi tiết ở [runbook](operations/runbook.md).

## 7. Rủi ro và giới hạn đã biết

| Vấn đề | Ảnh hưởng | Ưu tiên đề xuất |
|---|---|---|
| Gateway tin `principal_id` do client gửi khi tạo run | Có thể tạo run dưới tên người khác | P0 |
| Khóa tài khoản mất nếu gateway dừng đột ngột; chưa có chức năng mở khóa | Người bị khóa dùng lại được, hoặc khóa nhầm thì không gỡ được | P1 |
| Trần chi phí không chặn run thường | Vượt ngân sách | P1 |
| CORS cho phép mọi nguồn | Tăng rủi ro khi trình duyệt bị lợi dụng | P1 |
| `AEGIS_WEBHOOK_SECRET` (ký thông báo gửi đi) có giá trị mặc định trong mã nguồn | Có thể giả mạo thông báo nếu quên đặt; không còn dùng để nhận quyết định | P1 |
| Token node dùng chung | Một node bị chiếm có thể giả làm node khác | P1 |
| `/metrics` không cần đăng nhập | Lộ thông tin vận hành | P2 |

## 8. Lộ trình đề xuất

Thứ tự dưới đây là đề xuất dựa trên hiện trạng code, chưa được chủ sản phẩm duyệt.

1. **Giữ lời hứa kiểm soát:** trần chi phí chặn mọi run, lưu ngay khi khóa tài khoản, sửa lỗi mạo danh.
2. **Đo được:** phát số đo SLO.
3. **Khép vòng factory:** xử lý kết quả tự cải tiến (chấm điểm, benchmark và trả lời về nguồn đã nối).
4. **Hoàn thiện hoặc cắt bỏ** các phần 🔌 còn lại.
5. **Mở rộng sang khối nghiệp vụ:** nguồn dữ liệu chỉ đọc và Ops Runner.

## 9. Cần chủ sản phẩm quyết định

- [ ] Khách hàng hoặc phòng ban thí điểm đầu tiên là ai?
- [ ] Chỉ số thành công của giai đoạn thí điểm là gì?
- [ ] Mốc thời gian và ngân sách?
- [ ] Khối nghiệp vụ có thuộc bản phát hành đầu không? Hiện chưa có code.
- [ ] LLM mặc định là tự vận hành, kết hợp hay cloud? Code hiện chỉ đặt được một chế độ cho cả gateway (`AEGIS_WORKSPACE_MODE`), trong khi kiến trúc yêu cầu theo từng workspace.
- [ ] Ngân sách tính theo USD hay token, và khi chạm trần thì dừng ngay hay xin duyệt thêm?
- [ ] Quy định dữ liệu nào phải tuân thủ?
- [ ] Đội nào vận hành sau khi triển khai?

## 10. Giữ tài liệu này đúng

- Khi một tính năng đổi trạng thái, sửa bảng ở mục 4 trong cùng PR.
- Chỉ ghi ✅ khi `cmd/gatewayd` hoặc `node-daemon/daemon.mjs` thật sự gọi tới code đó. Có test riêng là chưa đủ.
- Cập nhật ngày và commit ở đầu tài liệu sau mỗi lần đối chiếu toàn bộ.

**Tài liệu liên quan:**
[Kiến trúc nền tảng](architecture/AEGIS_PLATFORM_ARCHITECTURE.md) ·
[Định hướng Software Factory](architecture/aegis-software-factory-direction.md) ·
[Tiến độ F15–F21](superpowers/specs/2026-12-22-aegis-software-factory-progress.md) ·
[Quy tắc chịu lực](architecture/load-bearing-rules.md) ·
[Runbook](operations/runbook.md)
