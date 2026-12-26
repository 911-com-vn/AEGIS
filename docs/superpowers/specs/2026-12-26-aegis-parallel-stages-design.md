# Thiết kế: chạy song song nhiều bước trong một work item (đợt 3, phần L)

**Ngày:** 2026-12-26
**Trạng thái:** mục 2 đã cài đặt (F16-Δ10); phần song song chờ nhu cầu thật
**Delta:** `F16-Δ10` là mục 2; song song sẽ lấy số sau
**Đề xuất:** làm điều kiện tiên quyết (mục 2) ngay; phần song song chờ đến khi có nhu cầu thật.

## 1. Hiện trạng ràng buộc

| Ràng buộc | Ở đâu |
|---|---|
| Mỗi work item chỉ có một run đang sống | index `stage_runs_one_live_uq` (migration `0017`) |
| Một `current_stage`, một `active_stage_run_id` | `workitem.WorkItem`; `driver.go`, `lifecycle.go` |
| Một bản clone cho mỗi work item trên mỗi node | F16-Δ6, `node-daemon` |
| Mọi chuyển trạng thái khoá dòng work item | `withWorkItemTx` |
| Ngân sách chung theo task, trừ khi run chạy | `svcCheckBudget`, `internal/budget` |
| Cổng duyệt gắn với một stage run | `gate_decisions`; nhóm dùng bản ghi `group_review` (F16-Δ7) |

## 2. Điều kiện tiên quyết: các bước phải chạy trên cùng một node

Một vấn đề **đang có, không phụ thuộc song song**, đã tái hiện bằng test hai node:

- `queue.DispatchHandler` chọn node ít tải nhất cho từng run (`PickNodeForEngine`), không nhớ node đã
  chạy bước trước.
- Bản clone nằm trên đĩa của node và không được đẩy đi đâu.

Vậy khi có từ hai node, bước sau có thể chạy trên bản clone sạch và không thấy thay đổi của bước
trước, không có lỗi nào báo ra.

**Đã sửa:** node nhận run đầu tiên được ghi vào `work_item_nodes` (migration `0033`); các run stage
sau của work item chỉ gửi đến node đó. Node offline thì run chờ, đến `AEGIS_STAGE_TIMEOUT` thì bị
chặn như khi không có node phù hợp. Node đang online nhưng không chạy được engine hoặc nhãn của bước
thì work item bị chặn ngay (`node_incapable`), không chạy trên bản clone sạch ở node khác. Lượt
foreman không sửa mã nên không bị ghim.

**Hệ quả:** factory có các bước cần khả năng nằm trên hai node khác nhau giờ bị chặn. Node mất hẳn
thì tạo work item mới, hoặc xoá dòng tương ứng trong `work_item_nodes` và chấp nhận mất thay đổi
chưa đẩy.

## 3. Phạm vi của đợt song song đầu tiên

**Làm:** tách ra một số nhánh cố định, khai trong blueprint, rồi gộp lại. Nhánh **chỉ đọc**: review bảo
mật, review hiệu năng, phân tích, kiểm tra.

**Không làm:** nhánh ghi mã (không có gộp mã); tách động theo danh sách; song song lồng nhau; gộp
kiểu "ai xong trước"; quá 4 nhánh.

Lý do: nhánh ghi mã kéo theo gộp xung đột, là phần khó và rủi ro nhất, còn nhánh chỉ đọc đã đủ cho
việc hay gặp nhất là nhiều người review cùng lúc.

## 4. Cú pháp

Một nhóm bước thêm `x-aegis.parallel: true`. Mỗi bước con là một nhánh.

```yaml
reviews:
  x-aegis: {parallel: true}
  start:
    to:
      - stage: security
        when: Always.
      - stage: performance
        when: Always.
  stages:
    security:    {worker: review, prompt: Review security.,    to: end}
    performance: {worker: review, prompt: Review performance., to: end}
  to:
    - stage: end
      when: Both reviews passed.
      x-aegis: {if: {output: security.approved, equals: true}}
```

Validator bắt buộc:

- `start.to` liệt kê đúng mọi bước con, mỗi bước một lần, từ 2 đến 4;
- bước con là bước lá, `to: end`, không có `gates`;
- worker của bước con có `profile: readonly`.

Công cụ Open Factory Spec khác sẽ đọc nhóm này như rẽ nhánh và chỉ chạy một bước. Đây là khác biệt
về nghĩa, phải ghi trong tài liệu.

## 5. Trạng thái

- `stage_runs` thêm cột `branch TEXT NOT NULL DEFAULT ''`. Index một-run-sống đổi thành
  `(work_item_id, branch)`. Migration mới, lấy số theo `CLAUDE.md`.
- Khi vào nhóm: ghi một stage run cha (`purpose=parallel_group`, `branch=''`, không có agent), rồi một
  run cho mỗi nhánh. `current_stage` là tên nhóm, `active_stage_run_id` là run cha.
- Mỗi run nhánh kết thúc thì xét dưới khoá dòng work item; nhánh cuối cùng kích hoạt gộp. Khoá sẵn có
  đủ để chỉ gộp một lần.
- Sự kiện `stage.started`, `stage.completed` thêm `branch`.
- Huỷ, quá giờ và `Tick` phải duyệt **mọi** run đang sống, không chỉ `active_stage_run_id`.

## 6. Gộp kết quả

`outputs` của nhóm là hợp của các nhánh, khoá dạng `<nhánh>.<khóa>`. `x-aegis.if` đọc được ngay, không
cần đổi `Condition`. `summary` của nhóm nối các tóm tắt theo tên nhánh. Cổng trên nhóm chạy như
F16-Δ7.

## 7. Hỏng một nhánh

- Nhánh lỗi được chạy lại theo luật hiện có (tối đa 2 lần), các nhánh khác chạy tiếp.
- Hết lượt: huỷ các nhánh còn sống, work item `blocked (branch_failed)`. Chỉ có gộp "tất cả".
- Chạy lại work item thì chạy lại cả nhóm. Giữ kết quả nhánh đã xong để đợt sau.
- Foreman không được gọi giữa chừng trong nhánh, nên không có `ask_human` theo nhánh.

## 8. Ngân sách và tài nguyên

- Kiểm tra ngân sách trước khi tách; trần của mỗi nhánh là phần còn lại chia số nhánh.
- Trần chỉ chặn run có báo chi phí giữa chừng, nên vẫn có thể vượt tối đa một lượt mỗi nhánh.
- Các nhánh chạy trên cùng node (mục 2). Node không đủ chỗ thì hàng đợi giữ lại, nhóm chạy chậm hơn
  chứ không lỗi.

## 9. Workspace

Các nhánh dùng chung bản clone của work item, mount **chỉ đọc**. Cần kiểm tra trước khi code: hồ sơ
`readonly` hiện được engine áp dụng bằng công cụ bị cấm, chưa chắc node mount `:ro`. Nhánh cần ghi
(ví dụ chạy test sinh file) không thuộc đợt này.

## 10. Phương án đã cân nhắc

| Phương án | Vì sao không chọn |
|---|---|
| Cho `to` nhiều đích cùng đi | `to` có nghĩa "cạnh đầu tiên đúng"; đổi nghĩa làm hỏng factory cũ |
| Mỗi nhánh là một work item con | Dùng lại được bộ máy, nhưng ngân sách, cổng, trả lời và huỷ phải xuyên qua cha–con |
| Để một agent tự chia việc cho subagent | Có sẵn hôm nay, không cần code; mất khả năng theo dõi và đổi model theo nhánh |

Phương án cuối là cách dùng tạm hợp lý cho đến khi có nhu cầu rõ.

## 11. Trình tự

1. Ghim work item vào node (mục 2). Đã làm.
2. Validator và compile cho `parallel`.
3. Migration và phần điều phối.
4. Kịch bản trọn vòng: hai nhánh xong, một nhánh hỏng, huỷ giữa chừng.
5. Console hiển thị nhánh (phía Local, sau phần I).

Ước lượng: 4 PR, chưa kể console.

## 12. Cần quyết

1. ~~Làm mục 2 ngay?~~ Đã làm.
2. Đợt song song đầu chỉ cho nhánh chỉ đọc? Đề xuất: **có**.
3. Code song song bây giờ hay chờ? Đề xuất: **chờ** đến khi đã chạy thật với agent thật và có factory
   cần nhiều review cùng lúc.
