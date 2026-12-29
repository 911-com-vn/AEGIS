# Viết blueprint: bốn cách phối hợp agent

`blueprint` trong `factory.yaml` nói một work item đi qua những bước nào. Trang này lấy bốn kiểu nhóm
(team mode) của agno làm mốc và chỉ ra cách viết tương ứng trong AEGIS.

| Kiểu của agno | Trong AEGIS | Mẫu có sẵn |
|---|---|---|
| `coordinate`: trưởng nhóm chọn ai làm tiếp | Bước có nhiều lối ra, chỉ ghi `when`: foreman đọc kết quả rồi chọn | Chưa có (xem dưới) |
| `route`: chuyển việc tới đúng một người | Lối ra có `x-aegis.if`: dữ liệu quyết định, không gọi foreman | `issue-triage`, `bug-fix` |
| `broadcast`: cả nhóm cùng nhận một đề | `x-aegis.bestOf`, cùng một worker | Không |
| `tasks`: chia việc thành danh sách, làm đến hết | Một bước lập kế hoạch, rồi một bước tự lặp | `plan-and-work` |

Quy tắc chung:

- Mỗi thời điểm một work item chỉ có một bước chạy, trừ các lần thử của `bestOf`. Nhóm bước (`stages`
  lồng nhau) cũng chạy lần lượt; `x-aegis.parallel` mới có trong
  [bản thiết kế](../superpowers/specs/2026-12-26-aegis-parallel-stages-design.md).
- Bước sau thấy `summary` và `outputs` của các bước trước. Bước có `contextMode: blind_review` thì không.
- Một bước chạy tối đa 10 lần cho mỗi work item. `x-aegis.maxEntries` hạ con số này; chạm trần thì việc
  dừng ở `stage_entry_limit`.

Các đoạn dưới đây là phần `blueprint` của `factory.yaml`. Mỗi `worker` cần một file
`workers/<tên>/worker.md`. Test `TestDocumentedBlueprintsCompile` biên dịch từng đoạn, nên sửa trang này
thì chạy lại `go test ./internal/factory/templates/`.

## coordinate: foreman chọn bước tiếp theo

Lối ra chỉ có `when` là câu chữ, nên sau mỗi bước foreman chạy một lượt để chọn. Foreman chỉ được chọn
trong các lối đã khai, và hỏi người khi không chắc. Mỗi lượt chọn tốn thêm một lần gọi model.

```yaml
blueprint:
  worker: foreman
  start:
    to: investigate
  stages:
    investigate:
      worker: researcher
      prompt: Find out what the work item needs and which parts of the code are involved.
      to:
        - stage: implement
          when: The cause is known and code has to change.
        - stage: document
          when: The code is right and only the documentation is wrong.
        - stage: end
          when: Nothing has to change.
    implement:
      worker: implement
      prompt: Make the change and run the tests.
      to:
        - stage: investigate
          when: The change showed that the cause is somewhere else.
        - stage: document
          when: The change is done and users will notice it.
        - stage: end
          when: The change is done and users will not notice it.
    document:
      worker: writer
      prompt: Update the documentation.
      to: end
```

Khác agno: foreman không tự nghĩ ra việc mới để giao, và không viết câu trả lời tổng hợp. Cần tổng hợp thì
thêm một bước cuối.

Trong các mẫu có sẵn, foreman chỉ được hỏi khi agent quên báo `outputs`, vì mọi lối ra đều có `if`.

## route: dữ liệu chọn một nhánh

Agent báo một giá trị trong `outputs`, `x-aegis.if` so giá trị đó (`equals`, `gte` hoặc `lte`). AEGIS tự
nhắc agent phải báo khóa nào, kiểu gì. Agent không báo thì foreman chọn thay.

```yaml
blueprint:
  worker: foreman
  start:
    to: classify
  stages:
    classify:
      worker: triage
      prompt: Say whether the work item is a "bug", a "question" or "other", in outputs.kind.
      to:
        - stage: fix
          when: It is a bug.
          x-aegis: {if: {output: kind, equals: bug}}
        - stage: answer
          when: It is a question.
          x-aegis: {if: {output: kind, equals: question}}
        - stage: end
          when: It is something else.
          x-aegis: {if: {output: kind, equals: other}}
    fix:
      worker: implement
      prompt: Fix the bug and run the tests.
      to: end
    answer:
      worker: triage
      prompt: Answer the question from the code. Do not change code.
      to: end
```

## broadcast: nhiều câu trả lời cho cùng một đề

`x-aegis.bestOf: 3` chạy cùng một worker ba lần (tối đa 3), mỗi lần trong bản sao riêng của repo; từ lần thứ
hai agent được yêu cầu đi hướng khác. Bước sau đọc được cả ba câu trả lời, và biết file của bản nào được giữ
(`files_kept`).

```yaml
blueprint:
  worker: foreman
  start:
    to: opinions
  stages:
    opinions:
      worker: advisor
      prompt: Propose a design for the work item, with its risks. Do not change code.
      x-aegis:
        bestOf: 3
        forbiddenPaths: ["**"]
      to: conclude
    conclude:
      worker: writer
      prompt: Compare the proposals of all attempts and write one recommendation. Do not change code.
      to: end
```

`forbiddenPaths: ["**"]` để một lần thử có sửa file bị loại; thiếu mọi kiểm chứng thì không bản nào
thắng và bản đầu tiên chạy xong được giữ.
Kiểm chứng tính mọi thay đổi của work item, nên đừng dùng `forbiddenPaths: ["**"]` ở bước đứng sau bước sửa code.

Engine **chưa hỗ trợ** giao một đề cho nhiều worker khác nhau cùng lúc. Muốn nhiều vai thì xếp các bước nối
tiếp nhau.

### bestOf cho bước sửa code

AEGIS chọn bản thắng bằng kết quả kiểm chứng: đạt, ít dòng thêm nhất, chạy nhanh nhất. Vì vậy bước này cần
`verifyCommands` hoặc `proveRedGreen`.

- Mỗi lần thử bắt đầu từ một bản sao của bản làm việc chính, tức là có sẵn thay đổi của các bước trước.
- Bước sau, lần sửa lại và lần chạy lại đều bắt đầu từ file của bản thắng. Node thay bản làm việc chính bằng
  bản thắng và xóa các bản thua khi bước kế tiếp bắt đầu. Với `x-aegis.publish`, pull request cũng lấy bản thắng.
- Không bản nào đạt thì xử lý như một lần chạy thường không đạt kiểm chứng: kết quả và file của bản đầu tiên
  chạy xong được giữ cho bước sau. Nếu blueprint quay lại đúng bước đó, mỗi lần thử làm tiếp trong bản sao của mình.
- Mọi bản đều lỗi giữa chừng thì cả bước được chạy lại như một lần chạy lỗi. Bản quá giờ bị dừng và bị loại;
  nếu không bản nào thắng, work item dừng ở `stage_timeout`.
- Cả vòng `bestOf` tính là một lần chạy trong `maxEntries` và trong trần 10 lần, nên tốn gấp mấy lần một bước
  thường. `budget.maxRunsPerTask` vẫn đếm từng lần thử.
- Bước dừng với lỗi `workspace_promote_failed` khi node không còn giữ bản thắng (ví dụ thư mục đã bị xóa).
  Thay đổi đó đã mất: hãy tạo work item mới.

## tasks: chia việc rồi làm đến hết

Một bước lập danh sách, một bước tự lặp và mỗi lần làm một việc. Mẫu `plan-and-work` là đoạn này cộng thêm
một bước review.

```yaml
blueprint:
  worker: foreman
  start:
    to: plan
  stages:
    plan:
      worker: planner
      prompt: Split the work item into at most 5 small tasks, in order. Report them in outputs.tasks. Do not change code.
      to: work
    work:
      worker: implement
      prompt: Do the first task of the plan that no earlier run of this stage has finished. Report in outputs.all_done whether every task is finished.
      x-aegis:
        maxEntries: 6
      to:
        - stage: end
          when: Every task is finished.
          x-aegis: {if: {output: all_done, equals: true}}
        - stage: work
          when: Tasks are left.
          x-aegis: {if: {output: all_done, equals: false}}
```

Các việc được làm lần lượt trên cùng một bản làm việc. Đặt `maxEntries` lớn hơn số việc tối đa, để còn chỗ
cho lần làm lại.
