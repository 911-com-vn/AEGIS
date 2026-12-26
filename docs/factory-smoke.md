# Kiểm chứng factory với agent thật

Các kịch bản trọn vòng trong `tests/e2e/` chạy với agent giả. Script này kiểm chứng trên hệ thống thật.

## Chuẩn bị

1. Gateway và ít nhất một node đang chạy, node có Docker và khóa API của model.
2. `--workspace-mount` của node chứa bản checkout của repo sẽ thử (`<mount>/<owner>/<name>`,
   `<mount>/<name>`, hoặc chính mount).
3. Đăng nhập: đặt `AEGIS_TOKEN`, hoặc chạy gateway với `AEGIS_DEV_AUTH=1`.

## Chạy

Chạy thử trước, không tốn tiền:

```bash
node scripts/factory-smoke.mjs --repo owner/name
```

Sau đó chạy một work item thật, trần 1 USD:

```bash
node scripts/factory-smoke.mjs --repo owner/name --run
```

Mỗi lần chạy tạo một factory mới tên `smoke-…`.

Gateway mặc định ở `http://127.0.0.1:8443`; đổi bằng `--gateway`. Các mẫu dùng engine `claude`;
thêm `--engine <tên>` để chạy bằng engine khác. `deepseek` chỉ trả lời bằng văn bản, nên chỉ hợp
với mẫu `issue-triage`.

## Đọc kết quả

- `state: done` và `ok`: factory chạy hết với agent thật.
- Dòng `note: the foreman was asked`: agent không báo `outputs` đúng tên hoặc kiểu, nên điều kiện
  `x-aegis.if` không quyết được. Đây là điều chưa biết lớn nhất, hãy ghi lại.
- `waiting at a gate`: vào console duyệt rồi theo dõi tiếp (thử bằng `--template spec-implement-review`).
- `FAIL: …`: gửi toàn bộ đầu ra của script cùng log của gateway và node (xóa khóa bí mật trước).
