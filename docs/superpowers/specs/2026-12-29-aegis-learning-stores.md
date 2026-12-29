# Sáu kho học của AEGIS (AG-10, AG-11)

Ý tưởng sáu kho lấy từ agno (`learn/`). AEGIS không lập kho mới: mỗi loại nằm ở bảng đã có. Migration `0072`.

## 1. Bản đồ

| Kho | Bảng và phạm vi | Ai được ghi | Vào prompt khi nào |
|---|---|---|---|
| Hồ sơ người dùng | `memory_entries`, `scope_kind = 'user'`, `kind = 'profile'` | Chỉ chính người đó | Run do chính họ khởi động qua `POST /api/v1/runs` |
| Ghi nhớ của người dùng | `memory_entries`, `scope_kind = 'user'`, loại khác | Chỉ chính người đó | Như trên |
| Ngữ cảnh phiên | `stage_runs.output_json`, `work_item_messages` (việc của factory); `agent_task_sessions` (bộ đếm và mã băm, không có nội dung) | Tự động | Bước sau của cùng việc. `agent_task_sessions` không vào prompt |
| Thực thể | `memory_entries`, `scope_kind` là `workspace` hoặc `factory`, `kind = 'fact'` | Người; admin duyệt | Sau khi duyệt: mọi run của workspace, hoặc mọi bước của factory |
| Tri thức chung | Bài học: `factory_lessons`. Quy tắc, playbook: `memory_entries` như trên. Đoạn trích: `knowledge_records` | Bài học: hệ thống đề xuất, admin duyệt. `memory_entries`: người ghi, admin duyệt. `knowledge_records`: chưa có đường ghi trong sản phẩm | Bài học: bước của factory, tối đa 5. `memory_entries`: như dòng trên. `knowledge_records`: bước của factory, nếu bật embedding |
| Quyết định | `decision_log` (chỉ thêm) | Hệ thống và người | Bước của factory, tối đa 5 mục, bọc là dữ liệu |

`scope_kind = 'agent'` là sổ tay riêng của một agent. Agent đọc qua API; nội dung không được đưa vào prompt của ai.

## 2. Quy tắc mà code giữ

- **Ghi nhớ cá nhân là riêng tư.** API chỉ trả cho chính người đó; admin cũng nhận 404. Danh tính lấy từ token, không
  lấy `principal_id` trong thân yêu cầu. Người gọi là agent thì không có ghi nhớ cá nhân.
- **Không vào run của factory**, kể cả việc do chính người đó tạo, vì kết quả của factory ai cũng đọc.
- **Không vào run có `session_id`**, vì người khác có thể tiếp tục phiên đó. Run con do agent khởi động cũng không nhận.
- **Mục dùng chung cần admin duyệt** (`approved_by`). Admin tự ghi thì coi như đã duyệt. Mục đã duyệt chỉ admin sửa được.
  Agent không ghi được mục dùng chung và không đọc được mục chưa duyệt.
- Mục có từ trước `0072` đều ở trạng thái chưa duyệt. Trước đây chúng cũng không vào prompt.
- Benchmark không nhận ghi nhớ, để kết quả so sánh được.
- Tắt cho workspace hoặc factory: đặt `auto_hydrate = false` ở memory binding. Lỗi đọc thì run vẫn chạy.

## 3. Học từ việc thành công

Khi PR đã merge và qua 24 giờ theo dõi với kết quả `clean`, hệ thống tạo bài học loại `solved` (vẫn chờ duyệt) nếu:

1. không ai tự thêm commit vào PR trước khi merge; và
2. CI hoặc người duyệt từng trả PR về cho agent, hoặc PR kết thúc gần nhất (trong 90 ngày) có chung file đã bị từ chối,
   bị hoàn tác hay làm hỏng nhánh chính.

Lời văn ghép từ dữ kiện đã lưu: đầu ra của CI, lời người duyệt, lý do đóng PR, danh sách file. Không dùng lời agent tự kể.
Merge bình thường không sinh bài học.

## 4. Dọn trí nhớ

Chạy cùng lịch dọn dữ liệu của gateway (lúc khởi động và mỗi giờ). Chạy lại không đổi gì thêm. Không xóa mục nào.

| Trường hợp | `factory_lessons` | `memory_entries` |
|---|---|---|
| Trùng sau khi bỏ khác biệt chữ hoa, khoảng trắng, dấu câu ở cuối từ | Giữ mục đã duyệt, không có thì giữ mục cũ nhất. Cộng bằng chứng, file và số lần dùng; mục kia thành `retired`, `merged_into` trỏ về mục giữ | Như vậy, trong cùng phạm vi, loại và người; mục kia thành `archived` |
| Cũ, chưa ai duyệt | Ứng viên quá 90 ngày: `retired` | Sổ tay agent 180 ngày không dùng: `archived` |
| Cũ, đã có người duyệt hoặc tự ghi | 90 ngày không dùng: đề xuất loại | 180 ngày không dùng: đề xuất loại |
| Không hơn nhóm đối chứng sau ít nhất 20 lần dùng | Đề xuất loại | Không đo |

Dấu câu trước hoặc giữa từ được giữ, vì có thể mang nghĩa: `--force`, `!ready`, `v1.2`. Đề xuất nằm ở cột
`retire_proposed`, tự rút lại khi không còn đúng. Bấm **Giữ lại** thì tính lại từ đầu. Mục khóa (`locked`) không bị đề xuất.

## 5. Code thư viện của `internal/knowledge`

- **Đã bỏ**, vì phần trên thay thế: `ShouldAutoCompound` (tự nâng thành tri thức không qua người, trái quy tắc 2),
  `Decay`, `FrictionScore`, `GapAdjustment`, `ShouldCapture`.
- **Giữ lại**: `memory_review.go` và `fact_line_parser.go` (route `/knowledge/memory/review` và console đang dùng);
  `symbolic.go` (việc khác).
