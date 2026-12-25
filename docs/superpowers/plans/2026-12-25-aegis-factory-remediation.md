# Kế hoạch sửa lỗi và cải tiến Software Factory

**Ngày:** 2026-12-25 · **Đối chiếu:** `main` tại `72085d2` · **Trạng thái:** chờ duyệt

## 1. Mục tiêu

Một work item chạy trọn từ lúc nhận việc đến `done` với cấu hình mặc định, qua node và agent thật,
có rẽ nhánh, cổng duyệt và nhóm bước lồng nhau. Sau đó mới mở rộng tính năng.

## 2. Lỗi cần sửa

"Test" = đã tái hiện bằng test thăm dò. "Đọc code" = chưa chạy thử, phải tái hiện trước khi sửa.

| ID | Lỗi | Nguyên nhân | Kiểm chứng | Nhánh |
|---|---|---|---|---|
| B1 | Node mặc định không nhận việc factory | `worker.Prepare` thêm `isolation:container`; node không khai báo nhãn này | Test | 0 |
| B2 | Quyết định rẽ nhánh hợp lệ bị coi là sai | Lượt foreman ghi đè `CurrentStage` bằng `transition`, `gate_when`... | Test | A |
| B3 | Cổng duyệt có `when` làm work item kẹt | Cùng nguyên nhân B2 | Test | A |
| B4 | Nhóm bước lồng nhau kẹt sau bước con đầu | Bộ điều phối tra bước ở phạm vi gốc, bỏ qua `CurrentScope` | Test | A |
| B5 | Từ chối duyệt mà work item vẫn đi tiếp | Đường tắt "một hướng đi" chạy trước khi xét quyết định của cổng | Test | A |
| B6 | Branch bị chính work item đó khóa | Khóa theo run, chỉ nhả khi work item kết thúc; chỉ lưu trong bộ nhớ | Test | A |
| B7 | Gateway không biết bước đã xong | Nghe sự kiện bị tắt khi NATS không có TLS và mật khẩu | Đọc code | 0 |
| B8 | Câu trả lời dự phòng của `claude` không tới được gateway | Node gửi trong `messages[]`, gateway không đọc trường này | Đọc code | B |

## 3. Quy tắc chạy song song

- Mỗi nhánh là **một phiên riêng, một branch riêng, một PR riêng**.
- Mỗi file nóng chỉ có **một nhánh được sửa** tại một thời điểm (bảng dưới).
- Số migration cấp trước: A `0028`, B `0029`, C `0030`, D `0031`, đợt 2 từ `0032`. Không sửa migration đã phát hành.
- Nhánh nào xong thì gộp `main` vào, chạy lại toàn bộ test, rồi mới merge.
- Theo `CLAUDE.md`: chạy `gitnexus impact` trước khi sửa, `detect-changes` trước khi commit.
  Thay đổi hành vi so với spec ghi thành delta `F16-Δ*`, `F17-Δ*`..., cập nhật `Spec-Rev`/`Impl-Rev`.
- Mỗi lỗi: viết test tái hiện (đỏ), sửa (xanh), commit cả hai cùng nhau. Không bỏ qua test.

| Nhánh | Được sửa |
|---|---|
| 0 (làm một mình) | `.github/`, `tests/`, `cmd/gatewayd/`, `internal/queue/`, `cmd/gateway/nats_consumer.go`, `deploy/`, `docker-compose.dev.yml`, và file của test đang fail |
| A | `internal/factory/workitem/`, `internal/factory/blueprint/` |
| B | `internal/queue/`, `internal/cluster/`, `cmd/gateway/nats_consumer.go`, `node-daemon/`, `deploy/`, `docker-compose.dev.yml` |
| C | `internal/factory/eval/`, `cmd/gatewayd/wire_eval.go`, `internal/router/factory_eval_routes.go` |
| D | `internal/factory/integration/`, `internal/factory/spendlimit/`, `cmd/gatewayd/wire_integration.go` |

## 4. Các đợt

### Đợt 0: nền móng (một nhánh, làm trước, chặn các đợt sau)

1. Sửa hai test Go đang fail sẵn và các test Node fail hoặc bị hủy, rồi **bật lại `ci.yml`** (đang tắt thủ công).
2. Bộ test chạy trọn vòng: Postgres, Redis, NATS thật, node thật, agent giả trả lời theo kịch bản.
   Kiểm tra **trạng thái cuối** của work item, không chỉ kiểm tra đã gửi việc.
3. Chốt **hợp đồng sự kiện** node → gateway: định dạng đầu ra của từng engine, có test cho cả hai phía.
4. Tách phần nối dây factory: mỗi miền một file `wire_*.go`; cho phép nhiều bộ nghe sự kiện kết thúc run.

**Xong khi:** CI xanh trên `main`; bộ test trọn vòng chạy được quy trình thẳng hai bước.
Trường hợp mặc định này cần B1 và B7, nên đợt 0 sửa luôn: bỏ qua nhãn `isolation:container` khi chọn node;
cấu hình mẫu NATS có TLS và mật khẩu, gateway báo lỗi rõ khi factory bật mà không nghe được sự kiện.

**Đã làm (2026-12-25).** Ngoài B1 và B7, test chạy trọn vòng lộ thêm các lỗi chặn đường này, đã sửa trong đợt 0:

- Node đọc payload NATS dạng `Uint8Array` bằng `toString()`, nên trên đường TLS mọi lệnh dispatch đều bị bỏ.
- Node bỏ qua biến `AEGIS_NATS_URL`, không gửi user và mật khẩu trong URL, và in cả mật khẩu ra log.
- Gateway không đọc câu trả lời nằm trong `messages[]` của turn event.


### Đợt 1: bốn nhánh song song

**A. Lõi điều phối** (nặng nhất, ưu tiên cao nhất)
1. B2, B3: lượt foreman không đổi `CurrentStage`; lưu bước đang xét trong `stage_runs`.
2. B4: hàm duy nhất lấy blueprint theo `CurrentScope`, dùng ở mọi chỗ tra bước.
3. B5: xét quyết định cổng trước đường tắt (ngữ nghĩa: mục 6, quyết định 1).
4. B6: khóa branch theo work item, lưu trong Postgres.
5. **Truyền ngữ cảnh:** bước sau và foreman nhận kết quả bước trước, câu trả lời của người dùng,
   lý do từ chối và `inputs` khai báo. Có giới hạn độ dài; kết quả của agent được đánh dấu là dữ liệu không tin cậy.

**Xong khi:** mọi lỗi B2–B6 có test trọn vòng; sau khi foreman quyết định, work item tới đúng bước.

**Đã làm (2026-12-25).** B2–B6 và truyền ngữ cảnh (F16-Δ1..Δ4). Sửa thêm: lượt foreman `gate_when` ghi quyết định cổng vào chính run của nó;
follow-up không đưa lựa chọn nào cho foreman; nhóm lồng nhau đọc lại `start_stage`. B2–B5 có test trọn vòng; B6 kiểm bằng test đơn vị và test Postgres,
vì API không cho gắn `repo` từ nguồn `api`. Chưa làm: cổng khai trên chính một nhóm bước vẫn bị bỏ qua.

**B. Đường thực thi**
1. B8 và các trường hợp đầu ra còn lại theo hợp đồng ở đợt 0, thử cả `claude`, `codex`, `agy`.
2. Đầu ra dài: giữ được khối `aegis-output` / `aegis-decision` khi bị cắt.
3. Kiểm tra node chỉ có Docker thường vẫn không nhận run `gvisor`/`microvm`.

**Đã làm (2026-12-25).** B8 (đã sửa từ đợt 0); test trọn vòng cho `claude`, `codex`, `agy`. Sửa thêm: token của `deepseek` bị gửi thành từng dòng
nên khối kết quả bị vỡ; đầu ra dài bị cắt giữa ký tự UTF-8 khiến Postgres từ chối và work item đứng yên. Bậc `gvisor`/`microvm` có test ở `internal/queue`.
Chưa thử: `deepseek` trọn vòng và agent thật.

**C. Đánh giá**
1. Run kết thúc thì tự xếp hàng chấm điểm.
2. Benchmark khởi chạy được các lần thử và nhận kết quả về.

**Đã làm (2026-12-25).** Xem F18-Δ1…Δ3. Sửa thêm ba lỗi khiến chấm điểm chưa từng chạy với Postgres: đọc cột NULL của `scorer_results`, sai tên trường
trong job judge, và trial không có `TaskSlug`. Còn lại: checkout `startingRepoRefs` (đợt 2, nhánh E); thử judge thật.

**D. Tích hợp và chi phí**
1. Nối `ReplySink`: trả lời về GitHub, Linear, Slack.
2. Áp dụng hạn mức chi tiêu theo thành viên lúc gửi việc (cần một điểm móc do A cung cấp).

**Đã làm (2026-12-25).** Xem F19-Δ3 và F20-Δ2; không cần migration 0031. Sửa thêm: mọi webhook F19 trả 401, và outbox Postgres ghi `id` rỗng.
Còn lại: thử với GitHub/Linear/Slack thật. Ngoài phạm vi: ngân sách theo task chưa bao giờ bị trừ chi phí model của `claude` (chi phí đến trên sự kiện giữa run).

### Đợt 2: độ bền và môi trường làm việc (sau khi A và B đã merge)

| Nhánh | Nội dung |
|---|---|
| E. Mã nguồn | Mỗi work item một worktree riêng; áp dụng `repositories`, `setupCommands`, `networkPolicy` |
| F. Độ bền | Thử lại bước lỗi có giới hạn; quá giờ thì dừng agent (dùng cơ chế hủy run ở PR #4); ghi dữ liệu trước rồi mới gửi việc (outbox) |
| G. Tự cải tiến | Kết quả run cải tiến thành đề xuất, chờ người duyệt; phụ thuộc C |

E và F cùng chạm `workitem/dispatch.go`: **F merge trước**, E chỉ thêm trường mới.

**F đã làm (2026-12-25).** Xem F16-Δ5. Không cần bảng outbox hay migration: stage run `queued` đã commit đóng vai trò outbox, nên token của worker không phải lưu xuống đĩa.

**E đã làm một phần (2026-12-25).** Xem F16-Δ6: bản clone riêng cho mỗi work item (thay cho `git worktree`, vì `.git` của worktree trỏ ra ngoài container), `repositories` và `setupCommands` đã áp dụng. `networkPolicy` chưa làm.

**G đã làm (2026-12-26).** Xem F20-Δ3. Tick tự động, regression gate và `definition_pr` chưa làm.

### Đợt 3: mở rộng

| Tính năng | Phụ thuộc | Song song được |
|---|---|---|
| Màn hình work item và sơ đồ blueprint trên console | API hiện có | Có, có thể bắt đầu từ đợt 2 |
| Điều kiện chuyển bước tính bằng dữ liệu; giới hạn vòng lặp | A | Gộp một nhánh |
| Chạy song song nhiều bước rồi gộp kết quả | A, E, F | Một mình; cần thiết kế riêng trước |
| Mẫu factory, chế độ chạy thử không tốn tiền | A | Có |

## 5. Trình tự

```
Đợt 0 ──► A ─┬─► F ──► E ──► chạy song song nhiều bước
          B ─┘
          C ─────► G
          D ─────► console, mẫu factory
```

Đường găng là **0 → A → F → E**. C và D không chặn ai.

## 6. Quyết định cần chủ sản phẩm chốt

1. **Từ chối duyệt mà bước không khai `onChangesRequested`:** đề xuất chạy lại chính bước đó kèm lý do,
   tối đa 2 lần, sau đó hỏi người. Khác với F16 §5.4 hiện tại, nên cần delta spec.
2. **NATS không TLS:** đề xuất giữ yêu cầu TLS cho production, cấp sẵn chứng chỉ cho môi trường dev.
3. **Hạn mức mới cho vòng lặp và thử lại:** đề xuất thử lại 2 lần mỗi bước, tối đa 10 lần vào cùng một bước.

## 7. Rủi ro

| Rủi ro | Cách giảm |
|---|---|
| Work item đang dở bị ảnh hưởng khi nâng cấp | Liệt kê item `blocked`/`failed` do B2–B6; có lệnh chạy lại, không tự sửa dữ liệu |
| Truyền ngữ cảnh mở đường cho prompt injection | Đánh dấu dữ liệu không tin cậy, giới hạn độ dài, cổng duyệt không đọc quyết định từ đầu ra stage |
| Chưa thử với agent và Docker thật | Trước khi phát hành mỗi đợt, chạy một work item thật trên máy có Docker |
