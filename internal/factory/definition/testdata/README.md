# Fixture kiểm thử F15 — Factory Definition as Code

Thư mục này là đầu vào cho unit test của `internal/factory/definition` (F15, Open Factory Spec v0.2.0).
Chỉ có file trong `internal/factory/definition/testdata/` nằm trong lane QA này.

## Cây thư mục

| Fixture | Nội dung | Kỳ vọng |
|---|---|---|
| `valid/minimal/` | Cây thuần Open Factory Spec v0.2.0, **không** có `x-aegis`: `factory.yaml` + `workers/foreman/worker.md` | 0 diagnostic, `sha256 = a213433bf99cc4a99d7008cb6bdf8528449ddf9cb8dacfbbb41e23bbf49c7a16` |
| `valid/crlf/` | Bản sao của `valid/minimal` nhưng **mọi file dùng CRLF** | 0 diagnostic, **cùng sha256** với `valid/minimal` → hash canonical không phụ thuộc line ending |
| `valid/full/` | Đủ resource §4.3 (workers, stages, automations, runners, webhooks, scorers, benchmarks + tasks, skills, imports, routers, self-improvement) kèm `x-aegis` hợp lệ | 1 lỗi `E0410_IMPORT_UNRESOLVED` tại `imports/shared.yaml:1:1` (xem "Mâu thuẫn cần chốt") |
| `valid/full-no-imports/` | Giống `valid/full` nhưng bỏ `imports/` | 0 diagnostic — đây là bản **xanh** cho unit test |
| `invalid/<CASE>/` | 60 case, mỗi case một lỗi chủ đích | xem `expected.json` trong từng case |
| `cases.json` | Catalogue của 60 case (mã lỗi, lý do, options, inject, mã quan sát được) | — |
| `expectations.json` | Kỳ vọng cho 4 cây `valid/` (sha256 + diagnostics) | — |

## Hợp đồng với test harness

Mỗi `invalid/<CASE>/expected.json` có cấu trúc:

```json
{
  "case": "E0401_REF_WORKER_MISSING",
  "target_code": "E0401_REF_WORKER_MISSING",
  "reason": "mô tả lỗi chủ đích",
  "validate_mode": "validate",
  "options": {"workspace_id": "ws-acme"},
  "inject_files": [],
  "expected_diagnostics": [
    {"code": "...", "path": "factory.yaml", "line": 9, "column": 11, "severity": "error", "pointer": "/blueprint/worker"}
  ]
}
```

Quy tắc bắt buộc khi harness đọc fixture:

1. **`expected.json` là file oracle, không phải một phần của definition.** Khi dựng `[]File` phải loại nó khỏi cây, nếu không validator sẽ báo thêm `W0301_UNKNOWN_PATH` tại `expected.json:1:1`.
2. `path` trong `expected_diagnostics` là **đường dẫn tương đối** so với thư mục case (dùng `/`, không `..`).
3. `validate_mode: "parse"` → dùng `definition.Parse([]File)` (chỉ L0/L1). Dùng cho `E0102_TREE_PATH_UNSAFE`: đường dẫn `..` không thể tồn tại trên đĩa nên phải chèn qua `inject_files`.
4. `options.workspace_id` → truyền vào `definition.Options{WorkspaceID: ...}` (dùng cho `E0518_XAEGIS_WORKSPACE_MISMATCH`).
5. `runtime_setup.symlink` → harness tạo symlink lúc chạy (dùng cho `E0103_TREE_SYMLINK`).
6. Diagnostics kỳ vọng là **tập đầy đủ** mà validator trả về, đã kiểm chứng từng dòng. Vài case có thêm mã `E0301_SCHEMA_UNKNOWN_FIELD` đi kèm: đó là cascade của chính JSON Schema v0.2.0 đã pin (các luật `not`/`oneOf` bị classifier hiện tại gán về `E0301`), không phải lỗi fixture.

## Bằng chứng hash không đổi (CRLF)

```text
valid/minimal   sha256 = a213433bf99cc4a99d7008cb6bdf8528449ddf9cb8dacfbbb41e23bbf49c7a16
valid/crlf      sha256 = a213433bf99cc4a99d7008cb6bdf8528449ddf9cb8dacfbbb41e23bbf49c7a16
```

Cùng nội dung khác line ending → cùng hash. Thứ tự file cũng không ảnh hưởng (hash canonical sort theo path).

## Mã lỗi chưa có fixture (khoản trống đã biết)

| Mã | Lý do |
|---|---|
| `E0525_SKILL_INVALID` | Đã khai báo trong `errors.go` nhưng validator **chưa emit**; thư mục case có `expected_diagnostics: []` và `"implemented": false` |
| `E0527_HARNESS_UNSUPPORTED` | Như trên |
| `E0528_HOOKS_UNSUPPORTED` | Như trên |
| `E0529_AUTH_SECRET_NOT_FORWARDABLE` | Như trên |
| `E0103_TREE_SYMLINK` | Cần symlink tạo lúc runtime (Windows + git không giữ symlink trong cây) |
| `E0104_TREE_TOO_LARGE` | Không tạo: file >1 MiB sẽ vi phạm chính cap của fixture |

## Mâu thuẫn cần chốt (spec §12 vs D-F15-7)

§12 yêu cầu `testdata/valid/full` "phải pass", nhưng F15 v1 (D-F15-7) **reject mọi import** với `E0410_IMPORT_UNRESOLVED`.
Cả hai không thể đúng cùng lúc. Fixture giữ cả hai biến thể:

- `valid/full/` — có `imports/` (theo yêu cầu lane), kỳ vọng đúng 1 lỗi `E0410` tại `imports/shared.yaml:1:1`.
- `valid/full-no-imports/` — không có `imports/`, kỳ vọng 0 diagnostic, dùng làm fixture xanh cho unit test.

Nếu lead chốt "import chỉ cảnh báo" thì `E0410` sẽ hạ xuống warning và `valid/full` sẽ xanh; nếu giữ nguyên thì unit test dùng `valid/full-no-imports/`.

## Giới hạn đã tuân thủ

- Mọi file < 1 MiB, mỗi cây < 8 MiB.
- Đường dẫn tương đối, dùng `/`, không có `..`, không absolute.
- Không có symlink trong cây (chỉ tạo lúc runtime cho case E0103).
- Schema v0.2.0 đã pin ở `internal/factory/definition/schemas/` — không sửa.

## Kiểm chứng đã chạy

```text
check.exe <mỗi thư mục fixture>          → 60/60 case khớp expected.json (0 sai lệch)
check.exe --parse --inject ... E0102     → E0102_TREE_PATH_UNSAFE tại ../escape.yaml:1:1
check.exe --symlink link.yaml:factory.yaml E0103 → E0103_TREE_SYMLINK tại link.yaml:1:1
check.exe --workspace ws-acme E0518      → E0518_XAEGIS_WORKSPACE_MISMATCH tại factory.yaml:9:16
```
