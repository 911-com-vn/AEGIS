# Kế hoạch: áp dụng các điểm tốt của Agno vào AEGIS

**Ngày:** 2026-12-29 · **Đối chiếu:** AEGIS `main` tại `5693ed3`, Agno tại `394164c` · **Trạng thái:** chủ dự án duyệt 2026-12-29, làm lần lượt không chờ số liệu giữa các đợt; Đợt 1 có code, mới thử với agent giả

Nguồn: báo cáo `agno-architecture-adoption-study.md` (26 mục, mã `AG-01` đến `AG-26`) và hai mục từ lần
đọc thứ hai (`Q1`, `Q2`). Báo cáo đọc AEGIS ở khoảng migration `0044`, nên cột **Đã có** dưới đây lấy từ
code hiện tại. Cả 28 mục đều nằm trong kế hoạch; mục đã có một phần thì chỉ làm phần còn thiếu.

## 1. Nguyên tắc

1. **Tự viết, không chép code.** Agno là Python, giấy phép Apache 2.0. Chỉ lấy ý tưởng.
2. **Mỗi mã việc là một PR nháp riêng**, có test tái hiện vấn đề trước khi sửa.
3. **Không nới hàng rào:** người merge, agent không tự duyệt việc rủi ro (D7), không sửa migration đã phát
   hành (R7). Số migration chọn lúc làm; hiện mới nhất là `0065`.
4. **Nối tới nơi dùng thật.** Một mục chưa xong khi mới có hàm thư viện: phải có chỗ gọi và một ca
   end-to-end. Nhiều phần hiện tại dừng ở mức thư viện.
5. **Mỗi đợt có điều kiện bắt đầu.** Đợt sau chờ số liệu của đợt trước, trừ khi chủ dự án quyết khác.

Cỡ việc: **S** là một PR nhỏ, **M** là một PR vừa, có thể kèm migration, **L** là nhiều PR.

## 2. Tổng quan

| Đợt | Chủ đề | Mục | Bắt đầu khi |
|---|---|---|---|
| 1 | An toàn và chi phí cho `aegis-self` | AG-18, Q1, AG-01, AG-04, AG-26 | Ngay |
| 2 | Tự chủ có kiểm soát, học từ kết quả | AG-02, AG-03, AG-05, AG-10, AG-11, Q2 | Đợt 1 xong và `aegis-self` có ít nhất 10 PR với model thật |
| 3 | Ngữ cảnh dài và đo chất lượng | AG-08, AG-17, AG-06, AG-07, AG-19, AG-20, AG-12 | Đợt 1 xong; có số liệu token của run thật |
| 4 | Quản trị cho nhiều người dùng | AG-21, AG-22, AG-16, AG-24, AG-25 | Trước khi thêm người dùng thứ hai |
| 5 | Nghiệp vụ | AG-09, AG-23 | AG-21 và AG-22 xong; chọn được một nguồn dữ liệu đầu tiên |
| 6 | Nhiều node, nhiều gateway | AG-13, AG-14, AG-15 | Có node thứ hai hoặc gateway thứ hai |

Đợt 2 và 3 độc lập, chạy song song được. Đợt 4 không phụ thuộc đợt 2 và 3.

## 3. Đợt 1: an toàn và chi phí

| ID | Đã có | Làm | File chính | Test bắt buộc | Cỡ |
|---|---|---|---|---|---|
| **AG-18** Thẻ rào ngẫu nhiên | Judge dùng thẻ cố định và lọc đúng chuỗi đó; biến thể chữ hoa hoặc có dấu cách lọt qua. Phần nhận issue **xóa** `</untrusted>` một lượt, nên `</untru</untrusted>sted>` ghép lại thành thẻ đóng thật | Một hàm dùng chung: thẻ mang nonce 128 bit từ `crypto/rand` cho mỗi lần gọi, không sửa nội dung. Dùng cho judge, issue, log CI, phát hiện và sự kiện webhook | `eval/judge.go`, `intake/github.go`, `integration/fanout.go`, `publish/publisher.go` | Chuỗi ghép ở trên, chữ hoa, dấu cách; nội dung nhắc tên thẻ giữ nguyên từng byte | S |
| **Q1** Hết hạn mức model | Node đã phân loại `quota` và `rate_limit` (`diagnostics.mjs`), gateway không đọc | Gateway đọc `diagnostic` của run lỗi. `quota`: dừng nhận việc mới cho engine đó đến giờ mở lại (không rõ giờ thì thử lại sau 1 giờ), việc đang làm chuyển sang chờ, không tính vào lượt thử. Console hiện engine nào hết và khi nào mở lại | `diagnostics.mjs`, `workitem/resilience.go`, `workitem/loop_brakes.go`, `intake/`, `AutonomyTab.tsx` | Run lỗi quota rồi hết giờ chờ thì chạy tiếp và xong; không mất lượt thử; engine khác không bị chặn | M |
| **AG-01** Phát hiện có bằng chứng | Tối đa 3 phát hiện mỗi lần quét, chống trùng theo file | Mỗi phát hiện kèm đường dẫn, dòng và đoạn trích. Gateway không thấy agent đọc file, nên node đối chiếu đoạn trích với đúng commit đã quét và gửi kèm SHA-256; không khớp thì bỏ phát hiện và ghi lý do | `intake/findings.go`, `node-daemon/`, mẫu `aegis-self` | Trích đúng, trích bịa, file không tồn tại, file đổi sau commit quét | M |
| **AG-04** Báo chỉ dẫn lạ, hỏi người | Foreman hỏi người được (`ask_human`); worker thì chưa | Mọi worker không có người trông phải trả `ignored_instructions` khi gặp chỉ dẫn trong dữ liệu; gateway ghi audit và hiện cảnh báo. Worker trả được `needs_input` kèm câu hỏi và phần đã làm, việc chuyển sang chờ người | `worker/`, `blueprint/envelope.go`, `workitem/lifecycle.go`, `attention_routes.go` | Issue cài lệnh: không bị làm theo, có cảnh báo. Worker hỏi, người trả lời, run sau nhận câu trả lời | M |
| **AG-26** Skill và cách phối hợp | Đã kiểm tên, thư mục, mô tả; tên chỉ nhận ASCII nên không cần chuẩn hóa NFKC. `bestOf` đã có | Cảnh báo khi skill khai `allowed-tools` mà AEGIS bỏ qua; kiểm độ dài `compatibility`. Bảng ánh xạ bốn kiểu phối hợp (`coordinate`, `route`, `broadcast`, `tasks`) sang blueprint, và một mẫu cho kiểu còn thiếu | `worker/skills.go`, `docs/`, `templates/` | Mỗi lỗi khai báo một ca; mẫu mới chạy trọn vòng | S |

**Xong khi:** bộ ca tấn công (issue, log CI, phát hiện, transcript) không ca nào đóng được thẻ; một lần
hết hạn mức giả lập không làm hỏng việc nào; phát hiện bịa bị loại trước khi tốn tiền sửa.

## 4. Đợt 2: tự chủ có kiểm soát và học

| ID | Đã có | Làm | Test bắt buộc | Cỡ |
|---|---|---|---|---|
| **AG-02** Tự nhận việc theo chính sách | Trần tiền mỗi ngày, số PR mở, danh sách người giao việc | Trạng thái `proposed` cho việc từ quét và lịch. Chính sách theo factory: tự nhận hay chờ người, nguồn, vùng file, mức rủi ro tối đa, số việc mở, tổng số lần nhận và ngày hết hạn. Hết hạn thì về chờ người. PR vẫn luôn chờ người merge | Từng giới hạn chặn đúng; hai lần quét cùng lúc không vượt `max_open` | M |
| **AG-03** Nhật ký quyết định | Lý do đóng PR và lý do duyệt nằm rải rác | Bảng chỉ thêm: quyết định, lý do, bối cảnh, người hoặc agent, việc liên quan. Kết quả là bản ghi mới trỏ về bản gốc. Tự ghi từ duyệt, đóng PR, từ chối đề xuất, trả lời câu hỏi; tìm được và đưa vào prompt trong khối dữ liệu | Không sửa hay xóa được; factory này không thấy của workspace khác | M |
| **AG-05** Sổ tay Markdown có phiên bản | Bộ nhớ có loại `playbook` | Trang Markdown cho workspace và factory, lưu theo phiên bản; ghi phải kèm phiên bản đã đọc, lệch thì trả 409. Agent chỉ đề xuất sửa, người duyệt. Kho dùng chung cho AG-12 và AG-09: `internal/pages` | Hai người sửa cùng lúc: không mất bản nào | M |
| **AG-10** Sáu kho học tách biệt | Bài học factory (ứng viên, duyệt, đo tác dụng); `memory_entries` có phạm vi | Ánh xạ sáu kho lên bảng hiện có, không tạo kho thứ hai: hồ sơ và ghi nhớ theo người dùng (riêng tư), tóm tắt phiên, thực thể, tri thức chung, quyết định (AG-03). Chỉ tóm tắt phiên được tự ghi; tri thức chung luôn qua duyệt. Học cả từ PR được merge không phải sửa | Ghi nhớ của người A không bao giờ vào prompt của người B; nội dung cài lệnh không thành tri thức | L |
| **AG-11** Dọn trí nhớ | Hàm `Decay` chưa ai gọi; đã có lịch dọn dữ liệu hằng ngày | Trong lịch đó: gộp mục trùng sau khi chuẩn hóa chữ, cho nghỉ mục cũ hoặc không hiệu quả. Chuyển sang `retired`, không xóa | Mục đang hiệu quả không bị động tới; chạy hai lần cho cùng kết quả | S |
| **Q2** Gói thuê bao | Chỉ chuyển API key vào container | Claude: token từ `claude setup-token`. Codex: `auth.json`, lưu mã hóa, một run mỗi lúc vì Codex thay token khi chạy, không ghi đè bản mới bằng bản cũ. Không bao giờ vào log, ảnh chụp hay prompt. Báo rõ chi phí là ước lượng | Hai run cùng lúc phải xếp hàng; token mới được giữ khi run bị giết | M |

**Điều kiện riêng của Q2:** chủ dự án xác nhận điều khoản của Anthropic và OpenAI cho phép dùng gói thuê
bao với agent tự động. **Quyết định 2026-12-29:** tạm thời bỏ qua `Q2`.

**Xong khi:** một tuần chạy với chính sách tự nhận, không lần nào vượt giới hạn; ít nhất một bài học hoặc
quyết định được dùng lại và đo được tác dụng.

## 5. Đợt 3: ngữ cảnh dài và đo chất lượng

| ID | Đã có | Làm | Test bắt buộc | Cỡ |
|---|---|---|---|---|
| **AG-08** Giữ trọn kết quả dài | Kết quả công cụ MCP của gateway bị cắt ở 20.000 ký tự, mất phần cuối. Có API `/mcp/read-tool-result` trên một kho trong bộ nhớ, nhưng kết quả bị cắt không được lưu vào đó và agent không có công cụ đọc | Lưu bản đầy đủ, trả phần đầu, phần cuối và mã. Thêm công cụ `aegis_read_result`, `aegis_search_result` (RE2, có trần). Gắn với run và workspace, xóa theo lịch dọn. Kết quả lệnh trong container do Claude Code và Codex tự quản lý, không thuộc mục này | Đọc lại được từng byte; run khác không đọc được | M |
| **AG-17** Phát lại khi không nối được phiên | Chống xóa nhầm run mới đã có; có gói bàn giao 32.000 ký tự | Khi không nối lại được phiên của engine: phát lại lịch sử có trần, giữ đầu và 400 ký tự cuối của mỗi kết quả vì mã thoát nằm ở đó | Đổi node giữa hai bước, agent vẫn biết bước trước làm gì | S |
| **AG-06** Cắt lịch sử an toàn | Node tính lúc nào nên nén nhưng chỉ ghi log. Claude Code và Codex tự nén | Chỉ cho engine mà AEGIS giữ hội thoại (`deepseek`, foreman): cắt không tách lời gọi khỏi kết quả, không cắt mất mã AG-08, tràn ngữ cảnh thì nén và thử lại một lần. Bỏ phần đếm token luôn bằng 0 trong daemon | Lịch sử sinh ngẫu nhiên: không lần cắt nào tách cặp | M |
| **AG-07** Tìm lại phần đã nén | Sự kiện gốc của run được lưu nguyên | Công cụ chỉ đọc `aegis_search_history` trên sự kiện gốc của đúng phiên đó, có trần kết quả | Tìm được giá trị đã bị tóm tắt mất; không đọc được phiên khác | S |
| **AG-19** Chấm bám nguồn | Chưa có | Loại scorer `groundedness`: chấm câu trả lời theo nguồn đã ghim phiên bản. Không tự mở URL do agent viết. Gọi công cụ thất bại chỉ chứng minh đã thử | Khẳng định không có nguồn bị trừ; URL nội bộ không bị gọi | M |
| **AG-20** Bộ đánh giá có tiêm lỗi | Benchmark, test ẩn, so sánh trước sau, từ chối kết luận khi thiếu lượt chấm | Công cụ giả theo đề, cấm công cụ chưa khai; kịch bản mất tri thức và lỗi MCP; dấu vân tay môi trường để không so hai lần chạy khác điều kiện; đánh dấu đề lúc đạt lúc trượt | Agent giả bịa câu trả lời khi mất nguồn phải trượt; khác dấu vân tay thì không so | M |
| **AG-12** Tri thức theo trang | Có embedding qua API, chưa có luồng nạp | Nạp `docs/` theo trang và phiên bản, duyệt cây, tìm chữ và đọc nguyên trang, không cần vector. Trích dẫn ghi phiên bản, trang đổi thì báo | Trang đổi giữa lúc đọc bị phát hiện; quyền đọc theo workspace | L |

Thứ tự: AG-08 trước AG-06 và AG-07. AG-12 trước khi dùng AG-19 cho tài liệu.

**Xong khi:** một run dài hơn cửa sổ ngữ cảnh vẫn trả lời đúng giá trị nằm ở phần đã nén; benchmark có ít
nhất 20 đề, trong đó 4 đề tiêm lỗi.

## 6. Đợt 4: quản trị cho nhiều người dùng

| ID | Đã có | Làm | Test bắt buộc | Cỡ |
|---|---|---|---|---|
| **AG-21** Tài khoản dịch vụ | Bảng `principals`; việc từ webhook và lịch chạy chung danh nghĩa hệ thống | Tài khoản cho từng factory hoặc tích hợp: vai trò, hạn mức riêng, ngày hết hạn, thu hồi. Kiểm quyền ngay trước mỗi lần chạy theo lịch | Thu hồi lúc việc đang chờ: việc không chạy. Chi tiêu tính đúng tài khoản | M |
| **AG-22** Luật cấm trong phân quyền | Scope và cờ quản trị | Luật cho phép và cấm, cấm thắng; danh sách không lộ tên tài nguyên bị cấm; không gỡ được quản trị viên cuối cùng; bật ở chế độ chỉ ghi nhận trước khi chặn | Mọi route danh sách của factory và run được quét bằng một test chung | L |
| **AG-16** Hàng đợi theo phiên | Chờ chỗ không tốn lượt thử; việc ở đúng node | Hai run cùng `session_id` không chạy cùng lúc; sửa prompt của run còn đang chờ, có ghi audit | Gửi hai run cùng phiên: chạy lần lượt. Sửa đúng lúc run bắt đầu: chỉ một kết quả | M |
| **AG-24** `aegis connect` | `cmd/aegis-cli`, `POST /mcp` | Lệnh nối Claude Code, Claude Desktop, Codex, Cursor: tạo tài khoản dịch vụ 90 ngày cho máy đó, ghi cấu hình, gọi thử `tools/list`; kèm `disconnect`, `status`, `--rotate`. Giữ nguyên phần cấu hình khác của người dùng. Cần AG-21 | Chạy hai lần không đổi gì; cấu hình hỏng thì dừng, không ghi đè; Windows và Linux | M |
| **AG-25** Cổng MCP và chuẩn liên hệ thống | MCP có xác thực và chính sách công cụ | Kiểm xung đột route lúc khởi động, kiểm `Host`; kiểu duyệt `audit` chỉ ghi sổ cho bước rủi ro thấp; thẻ mô tả A2A cho factory được công bố. AG-UI: chỉ viết đánh giá, rồi quyết định | `Host` giả bị từ chối; hành động rủi ro cao không chọn được kiểu `audit` | L |

**Xong khi:** một người dùng thứ hai nối máy của họ bằng một lệnh, chỉ thấy factory được phép, và bị thu
hồi quyền ngay khi gỡ tài khoản.

## 7. Đợt 5: nghiệp vụ

| ID | Đã có | Làm | Test bắt buộc | Cỡ |
|---|---|---|---|---|
| **AG-09** Kho file dùng chung trên Postgres | Bảng dữ liệu động của F21 | Kho file theo workspace và work item: phiên bản, hạn mức mỗi file và mỗi kho. Tên kho chỉ lấy từ danh tính đã xác thực, thiếu thì từ chối, không nhận từ tham số của model. Dùng cho bàn giao giữa các bước | Agent xin kho của người khác qua tham số: bị từ chối | M |
| **AG-23** Nguồn dữ liệu nghiệp vụ | `internal/opsrunner` có bộ chạy bước tối thiểu; `cmd/opsrunner` trống | Giao diện nguồn dữ liệu: mặc định chỉ đọc, có hạn thời gian, chạy bằng quyền của người hỏi. Lộ một công cụ `query_<nguồn>` hoặc từng công cụ. Làm **một** nguồn thật trước rồi mới tổng quát hóa | Người không có quyền không thấy dữ liệu; nguồn treo thì run vẫn kết thúc; mọi lần đọc có audit | L |

**Nguồn dữ liệu đầu tiên (chốt 2026-12-29):** Phòng Kế toán / Tài chính — adapter `finance_records` đọc chỉ-đọc (`pgx.ReadOnly` + `statement_timeout`) trên F21 `ws_tables`/`ws_records` (các bảng `finance_*` hoặc `access_policy.department = "finance"`), gắn trực tiếp vào `gatewayd` (REST `/api/v1/workspaces/:ws/ops/*`, MCP `aegis_ops_query`) và `cmd/opsrunner`.

## 8. Đợt 6: nhiều node, nhiều gateway

| ID | Đã có | Làm | Test bắt buộc | Cỡ |
|---|---|---|---|---|
| **AG-13** Điểm khôi phục sandbox | Mỗi việc ghim vào một node; lưu artifact trên đĩa hoặc S3 | Sau mỗi bước, nén workspace và phiên của engine, đặt tên theo SHA-256, lưu nơi chung. Kiểm toàn bộ symlink, trần kích thước. Node mất quá lâu thì việc sang node khác từ điểm gần nhất | Giết node giữa hai bước: việc xong ở node khác, cùng kết quả. Archive có symlink thoát ra ngoài bị từ chối | L |
| **AG-14** Giữ ấm và dừng có rào | Bể container ấm (tắt mặc định) | Giữ container của việc trong thời gian ngắn giữa hai bước. Khóa đăng nhập không bao giờ nằm trong điểm khôi phục. Dừng theo bốn bước có rào trong Postgres, để node cũ quay lại không ghi được nữa | Tìm khóa trong mọi archive: không có. Node cũ sống lại không công bố được kết quả | L |
| **AG-15** Luồng sự kiện nhiều gateway | Nối lại bằng `Last-Event-ID`, lưu trong bộ nhớ của từng gateway | Lưu sự kiện vào Redis Stream; số thứ tự luôn tăng; mỗi lần thử có thế hệ riêng, bản cũ không ghi được; một lần đọc Redis cho nhiều người xem | Nối lại qua gateway khác không mất và không lặp sự kiện; lần thử cũ không ghi được | M |

**Xong khi:** tắt một node và một gateway giữa lúc chạy, mọi việc vẫn xong đúng một lần.

## 9. Không lấy từ Agno

- Control plane bằng Python, tự tạo bảng lúc chạy, trạng thái giữ trong bộ nhớ giữa các gateway.
- Tự ghi tri thức chung không qua duyệt.
- Chặn cài lệnh chỉ bằng danh sách từ khóa.
- Tự duyệt hành động ghi ra ngoài hoặc phá hủy.

## 10. Rủi ro

| Rủi ro | Cách giảm |
|---|---|
| Làm nhiều thứ trước khi `aegis-self` chạy thật | Đợt 2 chờ 10 PR với model thật |
| Thêm thư viện không ai gọi | Nguyên tắc 4 |
| Nhiều bảng và kho chồng nhau | AG-10 ánh xạ lên bảng có sẵn; AG-05 và AG-12 dùng chung cách lưu phiên bản |
| Va chạm với phiên làm việc local | Chia theo làn trong `CLAUDE.md`; kiểm số migration trước khi tạo |

## 11. Theo dõi

| Mục | Trạng thái | PR |
|---|---|---|
| Đợt 1: AG-18, Q1, AG-01, AG-04, AG-26 | ✅ 5/5 (code), 🟡 chưa thử model thật | #106 |
| Đợt 2: AG-02, AG-03, AG-05, AG-10, AG-11 *(Q2 tạm bỏ qua theo quyết định 2026-12-29)* | ✅ 5/5 (Q2 ⏸️) | #106 |
| Đợt 3: AG-08, AG-17, AG-06, AG-07, AG-12, AG-19, AG-20 | 🟡 còn: nạp tài liệu từ repo theo lịch (AG-12), đủ 20 đề benchmark (AG-20) | #106, #108, #111 |
| Đợt 4: AG-21, AG-22, AG-16, AG-24, AG-25 | ✅ 5/5 | #106, #109 |
| Đợt 5: AG-09 (xong), AG-23 (xong + gắn adapter thật `finance_records` Phòng Kế toán trên REST/MCP/CLI) | ✅ 2/2 | #110 |
| Đợt 6: AG-15 (chạy được); AG-13, AG-14 mới có thư viện, chưa nơi nào gọi | 🟡 1/3 | #106, #110 |
