# Kế hoạch đợt 3: Software Factory

**Ngày:** 2026-12-26 · **Đối chiếu:** `main` tại `4bb7cd0` · **Trạng thái:** đã duyệt; H1–H5, H7 xong
**Tiếp nối:** [kế hoạch sửa lỗi](2026-12-25-aegis-factory-remediation.md) (đợt 0–2 đã merge)

## 1. Mục tiêu

Người vận hành nhìn thấy một work item đang ở đâu và vì sao, rẽ nhánh được theo dữ liệu thay vì
chỉ theo lời văn, và thử một factory mà không tốn tiền. Chạy song song nhiều bước làm sau cùng.

Đợt 3 mở rộng tính năng, nên đi sau việc kiểm chứng: toàn bộ đợt 0–2 mới chạy với `docker` và
agent giả.

## 2. Bước 0: kiểm chứng thật (chặn mọi việc khác)

Chạy trên máy có Docker, một factory hai bước, một cổng duyệt, agent thật:

| Cần thấy | Vì sao chưa chắc |
|---|---|
| Container ghi được vào bản clone của work item, node đọc được | Quyền file giữa user node và user 10001 chưa thử |
| `setupCommands` chạy trong image worker | Chỉ thử với docker giả |
| Agent trả khối `aegis-output` đúng định dạng | Chỉ thử với agent giả |
| Huỷ work item thì container dừng | Chỉ thử với docker giả |
| Run cải tiến chạy qua egress broker và ra đề xuất | Cần broker thật |

**Xong khi:** có ghi chép kết quả; mỗi lỗi có test tái hiện trước khi sửa.

## 3. H: trả nợ đợt 1–2

Xếp theo mức nguy hại. Làm trước các tính năng mới.

| ID | Việc | Ghi chú |
|---|---|---|
| H1 | Trả lời ngược gửi đúng thứ tự khi gửi lại | Kịch bản trọn vòng từng fail một lần; tái hiện trước |
| H2 | Run cải tiến kết thúc lúc gateway tắt không còn kẹt ở `running` | Quét định kỳ theo trạng thái run |
| H3 | Ngân sách theo task trừ chi phí model của `claude` | Chi phí đến trên sự kiện giữa run |
| H4 | Đề xuất cải tiến vẫn duyệt được khi chỉ có một admin | Quyết định 1 ở mục 7 |
| H5 | Cổng khai trên một nhóm bước có hiệu lực | Hiện bị bỏ qua |
| H6 | Dọn bản clone của work item đã kết thúc | Node giữ N ngày rồi xoá |
| H7 | Webhook duyệt `/api/v1/webhooks/approvals` hết trả 401 | |

**Đã làm (2026-12-26).** H1–H5. H4 giữ nguyên cấm tự duyệt, API và console nói rõ lý do.

H7 đã làm (F5-Δ1): [webhook quyết định phê duyệt](../specs/2026-12-26-aegis-approval-webhook-design.md).
Còn lại: H6 (phía Local).

L: [bản thiết kế](../specs/2026-12-26-aegis-parallel-stages-design.md) đang chờ duyệt. Điều kiện tiên quyết của nó (ghim các bước của một work item vào cùng node) đã làm: F16-Δ10, migration `0033`.

K đã làm phần gateway (F16-Δ9); phần console thuộc phía Local.

J đã làm (F16-Δ8, migration `0030` vì nhánh `local/approvals-ui-overhaul` đang dùng `0029`).

Chưa đưa vào đợt 3: `networkPolicy` (cần lớp chặn egress ngoài agent), `regressionGate`,
`definition_pr`, tick tự cải tiến tự động (tự chạy là tự tiêu tiền), artifact trên S3.

## 4. Các nhánh tính năng

### I. Console: thấy work item đang ở đâu

Hiện có: danh sách, chi tiết, bước đang chạy, cổng đang mở, màn hình đề xuất cải tiến.
Thiếu: lịch sử các bước và sơ đồ blueprint.

1. API `GET /api/v1/work-items/:id/stages`: mọi stage run (đã có `ListStageRuns`), kèm lần thử, lỗi, chi phí.
2. API `GET /api/v1/factories/:id/blueprint`: đồ thị đã biên dịch (bước, cạnh, cổng, nhóm) từ snapshot.
3. Sơ đồ blueprint vẽ bằng SVG, tô bước hiện tại và đường đã đi. Không thêm thư viện vẽ đồ thị.
4. Dòng thời gian các bước; lý do rẽ nhánh lấy từ evidence.

**Xong khi:** có test component, và mở được trên trình duyệt với dữ liệu từ gateway thật.

### J. Điều kiện theo dữ liệu và giới hạn vòng lặp

Cạnh của blueprint cho phép khóa `x-`, nên không phá Open Factory Spec:

```yaml
to:
  - stage: review
    when: Tests passed.
    x-aegis:
      if: { output: tests_passed, equals: true }
  - stage: implement
    when: Anything else.
```

1. Xét `x-aegis.if` trên `outputs` của bước vừa xong, theo thứ tự cạnh. Chỉ có `equals`, `gte`, `lte`;
   không có ngôn ngữ biểu thức.
2. Không cạnh nào quyết được bằng dữ liệu thì mới gọi foreman như hiện nay.
3. `x-aegis.maxEntries` trên bước, mặc định và trần là 10.
4. Validator báo lỗi điều kiện sai kiểu; evidence ghi `method: data`.

`outputs` do agent viết, nên điều kiện này đáng tin bằng agent đó. **Cổng duyệt không được mở hay
đóng bằng `outputs`.**

**Xong khi:** kịch bản trọn vòng đi đúng cạnh mà không có lượt foreman nào.

### K. Mẫu factory và chạy thử không tốn tiền

1. Ba mẫu nhúng sẵn: spec → implement → review; sửa bug; phân loại issue.
2. `POST /api/v1/factories/:id/dry-run`: **không gửi run nào**. Trả từng bước với worker, engine, model,
   nhãn node cần có, cổng, và cảnh báo nếu không có node nào đáp ứng.
3. Console: tạo factory từ mẫu; xem kết quả chạy thử cạnh sơ đồ.

**Xong khi:** mỗi mẫu qua validator và chạy trọn vòng với agent giả; test chứng minh dry-run không enqueue.

### L. Chạy song song nhiều bước (thiết kế trước, chưa code)

Hiện mỗi work item có một `current_stage` và một bản clone. Song song đụng cả hai, nên cần tài liệu
thiết kế trả lời: cú pháp `x-aegis` cho tách và gộp; trạng thái nhiều bước cùng chạy; mỗi nhánh một
bản clone hay dùng chung; gộp mã xung đột; cổng duyệt và ngân sách khi một nhánh hỏng.

**Xong khi:** tài liệu được duyệt. Code là đợt 4.

## 5. Trình tự và phân công

```
Bước 0 ──► H ──► J ──► K
      └──► I (API trước, giao diện sau)          L (chỉ tài liệu, bất cứ lúc nào)
```

Theo giao thức Cloud–Local trong `CLAUDE.md`:

| Bên | Việc |
|---|---|
| Local | Bước 0; giao diện của I và K; H6 (`node-daemon/`) |
| Cloud | H1–H5, H7; API của I; J; dry-run và mẫu của K; tài liệu L |

- I và J cùng đọc `internal/factory/blueprint/`; J sửa trước.
- Mỗi nhánh một PR. Phiên Cloud hiện chỉ được đẩy lên một branch, nên các nhánh Cloud làm lần lượt.
- Thêm migration thì lấy số theo quy tắc trong `CLAUDE.md` (hiện cao nhất là `0028`).
- Đổi hành vi thì ghi delta `F16-Δ*`, `F20-Δ*`.

## 6. Ước lượng

Theo số PR, không theo ngày: H 2 PR, I 2 PR, J 1 PR, K 2 PR, L 1 tài liệu.

## 7. Quyết định cần chốt

1. **Một admin duy nhất bấm Run now thì ai duyệt đề xuất?** Đề xuất: giữ cấm tự duyệt; cho tick hệ
   thống hoặc admin thứ hai, và console báo rõ khi không có ai đủ quyền.
2. **Giữ bản clone bao lâu sau khi work item kết thúc?** Đề xuất 7 ngày.
3. **Song song nhiều bước có thật sự cần?** Đề xuất chỉ viết thiết kế, rồi quyết sau khi có người dùng thật.

## 8. Rủi ro

| Rủi ro | Cách giảm |
|---|---|
| Làm tính năng trên nền chưa thử với agent thật | Bước 0 chặn các nhánh khác |
| Agent khai `outputs` sai để rẽ nhánh | Cổng duyệt không phụ thuộc `outputs`; evidence ghi giá trị đã xét |
| Sơ đồ sai với nhóm lồng nhau | Test với blueprint lồng hai tầng |
| Hai bên sửa cùng file | Phân công ở mục 5; rebase trước khi merge |
