# AEGIS Overnight Software Factory — Spec Delta Tổng (7 Hạng Mục)

> **Spec-Rev:** `2026-12-27.1`  
> **Impl-Rev:** `2026-12-27.1-w2` *(Đợt 1 & Đợt 2 hoàn tất: `F16-Δ11..14`, `F17-Δ30..31`, `F15-Δ1`, `F19-Δ5`, `F20-Δ5`)*  
> **⚠️ Pending Deltas:** `F16-Δ15`, `F17-Δ32`  
> **Phạm vi:** Mở rộng AEGIS Software Factory (`F15–F20` + `node-daemon`) với 7 năng lực vận hành ca đêm tự chủ (Overnight Factory), giữ 100% tương thích Open Factory Spec v0.2.0 qua namespace `x-aegis` và tuân thủ tuyệt đối luật migration R7.

---

## 1. Tổng quan & Phân đợt triển khai

| Đợt | Hạng mục | Delta IDs | Trạng thái | Ghi chú làn Cloud ↔ Local |
|---|---|---|---|---|
| **Đợt 1** | **#1** Harness-side `verifyCommands` + `maxAddedLines` (`insertions`) + `forbiddenPaths` | `F16-Δ11`, `F17-Δ30` | ✅ Xong (`local/overnight-factory-wave1`) | Backend `internal/factory/*` + `node-daemon/executors/verify_commands.mjs` |
| **Đợt 1** | **#2** Blind / Fresh-eyes Reviewer (`contextMode: blind_review`) | `F16-Δ12` | ✅ Xong (`local/overnight-factory-wave1`) | `internal/factory/definition`, `blueprint`, `workitem` |
| **Đợt 1** | **#5** Nâng cấp Factory Templates & Worker Prompts (`night-shift-queue`, `weekly-gardening`, 3 Codex rules) | `F16-Δ13` | ✅ Xong (`local/overnight-factory-wave1`) | `internal/factory/templates/*` |
| **Đợt 2** | **#3** Strict 4-Field Ticket Contract & Time/Diff Budget Prompt Injection | `F16-Δ14`, `F17-Δ31` | ✅ Xong (`local/overnight-factory-wave2`) | `internal/factory/workitem`, `worker/prompt.go` |
| **Đợt 2** | **#4** Factory Kill Switch (`paused`), Shift Window (`dispatchStart`/`dispatchCutoff`) & Morning Digest | `F15-Δ1`, `F19-Δ5`, `F20-Δ5` | ✅ Xong (`local/overnight-factory-wave2`) | Migration `0043_factory_ops_controls.sql`, `automation`, `metrics`, `admin-console` |
| **Đợt 3** | **#6** Best-of-N (`x-aegis.bestOf`) Tournament với Mechanical Winner Selector | `F16-Δ15` | ⬜ Chờ Đợt 2 | Migration `0044+` (`stage_runs.branch`), `workitem/tournament.go`, `node-daemon` |
| **Đợt 3** | **#7** Pre-warmed Repo Cache & Warm Pool Activation + Egress Allow-list Verification | `F17-Δ32` | ⬜ Chờ Đợt 2 | `node-daemon/executors/repo_cache.mjs`, `container.mjs`, Linux Docker/runsc CI |

---

## 2. Đợt 1 — Chi tiết đặc tả kỹ thuật

### 2.1. Hạng mục #1 (`F16-Δ11` / `F17-Δ30`): Trusted Harness Verification, Insertions Budget & Forbidden Paths

#### Mục tiêu
Chấm dứt việc blueprint phụ thuộc hoàn toàn vào lời tự khai của agent trong khối `` ```aegis-output ``. Lệnh kiểm chứng (`verifyCommands`), ngân sách dòng thêm mới (`maxAddedLines` — kiểm soát theo **`insertions`** để không phạt PR xóa dead code), và danh sách đường dẫn cấm (`forbiddenPaths`) phải do **harness chạy độc lập ngoài agent** và không thể bị agent giả mạo.

#### Cú pháp `x-aegis` trên Blueprint Stage
```yaml
stages:
  implement:
    worker: implement
    prompt: Implement the ticket.
    x-aegis:
      maxEntries: 3
      verifyCommands:
        - "npm run typecheck"
        - "npm test -- billing"
      verifyTimeoutSec: 300        # optional, default 300, range [10..1800]
      maxAddedLines: 1500          # optional, kiểm soát theo git diff insertions (>= 1)
      forbiddenPaths:              # optional, max 32 glob patterns, không chứa ".."
        - "db/migrations/**"
        - "infra/**"
        - ".env*"
    to:
      - stage: review
        when: Harness verify passed within insertions budget and policy.
        x-aegis: {if: {output: "verify.passed", equals: true}}
      - stage: implement
        when: Harness verify failed.
        x-aegis: {if: {output: "verify.passed", equals: false}}
```

#### Quy tắc Validator (`internal/factory/definition/xaegis.go`)
- `verifyCommands`: mảng 1..10 chuỗi không rỗng (mỗi chuỗi ≤ 512 ký tự).
- `verifyTimeoutSec`: số nguyên `10..1800`.
- `maxAddedLines`: số nguyên `1..100000`.
- `forbiddenPaths`: mảng 1..32 chuỗi glob không rỗng (mỗi chuỗi ≤ 256 ký tự, cấm `..` và đường dẫn tuyệt đối bắt đầu bằng `/` hoặc `\\`).

#### Thực thi trên `node-daemon` (`node-daemon/executors/verify_commands.mjs`)
1. Khi stage hoàn tất với exit code `0` và `d.context.verify` tồn tại, `node-daemon` chạy `runHarnessVerify({ cwd, verifySpec })` **sau khi tiến trình agent đã kết thúc**.
2. **Môi trường sạch (fail-closed):** chỉ giữ tập biến an toàn (`PATH`, `LANG`, `LC_*`, `TERM`, `TMPDIR`, `HOME=/tmp`), **tuyệt đối không truyền API keys, `GH_TOKEN`, hay `AEGIS_WORKLOAD_TOKEN`**.
3. **Git an toàn:** mọi lệnh `git` chạy với `-c core.hooksPath=/dev/null -c core.fsmonitor=false`.
   - Tính diff so với `base_ref` (nếu có) hoặc `HEAD` (kèm thay đổi chưa commit + file untracked).
   - `diff_added`: tổng số dòng thêm mới (`insertions`) trên các file text (file binary không gây lỗi parse).
   - `diff_deleted`: tổng số dòng xóa (`deletions`).
   - `diff_ok`: `max_added_lines <= 0 || diff_added <= max_added_lines`.
   - `forbidden_touched`: danh sách file thay đổi khớp bất kỳ pattern nào trong `forbidden_paths`.
   - `forbidden_ok`: `forbidden_touched.length === 0`.
4. Chạy tuần tự `verify_commands` qua `sh -c` (dừng ngay tại lệnh đầu tiên trả `exit_code != 0`, giữ `output_tail` tối đa 4KB).
5. Trả object `harness_verify` trong payload NATS `completed` (kênh điều khiển tin cậy của daemon, tách biệt hoàn toàn với stdout của agent):
   ```json
   {
     "exit_code": 0,
     "runtime_ms": 1420,
     "diff_added": 218,
     "diff_deleted": 640,
     "max_added_lines": 1500,
     "diff_ok": true,
     "forbidden_touched": [],
     "forbidden_ok": true,
     "passed": true,
     "output_tail": ""
   }
   ```

#### Chống giả mạo & Merge ưu tiên trong F16 (`internal/factory/workitem/verify_gate.go`)
- Gateway trích `harness_verify` từ `ev.Data["harness_verify"]` qua `workitem.HarnessVerifyPayload(ev.Data)` và truyền vào `OnRunTerminal(..., outputJSON, ...)`.
- `onRunTerminal` parse agent `aegis-output` bình thường nhưng **luôn xóa mọi khóa `_verify` do agent tự ghi** và gắn `_verify` thật từ `outputJSON` của daemon.
- `MergeTrustedOutputs(outputText, outputJSON)` (dùng trong `svcTransitionEval` và `svcHandleForemanTerminal`):
  1. Lấy `outputs` từ `blueprint.ParseOutput(outputText)`.
  2. **Xóa sạch** mọi khóa bắt đầu bằng `verify.` do agent tự khai báo.
  3. Nếu `outputJSON["_verify"]` tồn tại, bơm các khóa tin cậy: `verify.passed`, `verify.exit_code`, `verify.runtime_ms`, `verify.diff_added`, `verify.diff_deleted`, `verify.diff_ok`, `verify.forbidden_ok`, `verify.forbidden_touched_count`.
- Nếu `verify.forbidden_ok == false`, `svcHandleTerminalRun` ghi thêm event `stage.policy_violation` và audit ledger với danh sách `forbidden_touched`.
- Trong `svcPrepare`, khi `e.If.Output` bắt đầu bằng `verify.`, không nhắc agent tự khai báo mà nhắc rằng hệ thống sẽ tự kiểm chứng sau lượt chạy.

#### Tích hợp F18 Deterministic Scorer (`internal/factory/eval/deterministic.go`)
- Bổ sung 2 deterministic rule mới (0 token):
  - `diff_max_added`: kiểm tra `_verify.diff_added <= max_added_lines`.
  - `forbidden_paths_clean`: kiểm tra `_verify.forbidden_ok == true`.

---

### 2.2. Hạng mục #2 (`F16-Δ12`): Blind / Fresh-eyes Reviewer (`contextMode: blind_review`)

#### Cú pháp `x-aegis`
```yaml
stages:
  review:
    worker: review
    prompt: Review the change against the ticket outcome and constraints.
    x-aegis:
      contextMode: blind_review   # "full" (default) | "blind_review"
```
- Hỗ trợ trên cả stage (`allowedStageXAegisKeys`) và worker (`allowedWorkerXAegisKeys`); giá trị ở stage ghi đè worker.
- Validator phát cảnh báo `W0540_BLIND_REVIEW_NOT_READONLY` nếu stage bật `contextMode: blind_review` mà worker không khai báo `x-aegis.profile: readonly`.

#### Hành vi Runtime
1. `svcStageContextWithMode(ctx, wi, contextMode)`:
   - Khi `blind_review`: **ẩn hoàn toàn** `summary` và `outputs` tự do của các stage `implement` trước đó.
   - Chỉ cung cấp:
     - Đề bài gốc của work item (có sẵn trong prompt)
     - Kết quả xác thực khách quan `_verify` của stage hoàn tất gần nhất (nếu có)
     - Quyết định gate và tin nhắn trực tiếp từ con người (`role == "user"`).
2. `SessionKey` trong `svcDispatch`: khi `contextMode == "blind_review"`, gắn thêm `stageRunID` (ví dụ `wi|scope|worker|srID`) để bắt buộc phiên mới hoàn toàn (không resume session cũ).

---

### 2.3. Hạng mục #5 (`F16-Δ13`): Nâng cấp Factory Templates & Worker Prompts

1. Nâng cấp `workers/*/worker.md` của 3 template hiện có (`bug-fix`, `spec-implement-review`, `issue-triage`):
   - Tích hợp **3 Working Rules từ Codex system prompt** (*On pushback*, *On blockers*, *On long runs*) và quy tắc **Park sau 20 phút** (*ghi `NOTES.md` rồi dừng, không hack test*).
   - Reviewer prompt áp dụng câu hỏi trọng tâm: *"What would someone relying on this change implement or test wrongly?"* + kiểm tra không xóa/yếu hóa/skip test + định dạng `PASS` hoặc `FAIL` tối đa 5 mục `file:line · lỗi · cách sửa`.
   - `bug-fix` và `spec-implement-review` đặt `contextMode: blind_review`, `profile: readonly`, `reasoningLevel: low` cho worker/stage `review`.
2. Bổ sung 2 template mới trong `internal/factory/templates/`:
   - `night-shift-queue`: Foreman + Implement (`medium`, `maxEntries: 3`, `maxAddedLines: 1500`, `forbiddenPaths`) + Blind Review (`low`, `readonly`, `contextMode: blind_review`).
   - `weekly-gardening`: Worker `readonly` quét repo đối chiếu `docs/architecture.md` và `docs/style.md`, đề xuất tối đa 5 drift nhỏ (budget 30m, ≤300 dòng thêm mới), không sửa code.
3. Đồng bộ danh sách template hiển thị sang `admin-console/src/lib/factoryTemplates.ts`.

---

## 3. Đợt 2 — Đặc tả tóm tắt (Triển khai sau Đợt 1)

### 3.1. Hạng mục #3 (`F16-Δ14` / `F17-Δ31`): Strict 4-Field Ticket Contract & Budget Injection
- `x-aegis.ticketContract: {mode: "freeform"|"strict", onMissing: "reject"|"park_human"}` trên Factory.
- Yêu cầu đủ 4 trường `outcome`, `constraints`, `verify`, `budget` (qua JSON `source_ref.ticket` hoặc Markdown trong `body`).
- `internal/factory/worker/prompt.go` tự động bơm block `## Execution Budget & Boundaries` (time budget từ `StageTimeout`, `maxAddedLines`, `forbiddenPaths`, `attempt/maxEntries`, park rule).

### 3.2. Hạng mục #4 (`F15-Δ1` / `F19-Δ5` / `F20-Δ5`): Kill Switch, Shift Window & Morning Digest
- Migration mới `0043+`: thêm `paused`, `paused_at`, `paused_by`, `pause_reason` vào `factories`.
- API `POST /api/v1/factories/{id}/pause` & `/resume` (human-only, audit). `CronTick` ghi `skip_reason="factory_paused"`, `svcRunStage` defer.
- `x-aegis.shiftWindow: {timezone, dispatchStart, dispatchCutoff, weekdaysOnly}` hỗ trợ khung qua nửa đêm (`22:30` → `06:30`).
- `internal/factory/metrics/digest.go`: Morning Digest ≤25 dòng, 100% dữ liệu thật từ Postgres (`not logged` nếu thiếu), thứ tự: (1) Parked/`awaiting_human` → (2) PR diff lớn nhất → (3) PR xanh nhỏ → (4) Totals.

---

## 4. Đợt 3 — Đặc tả tóm tắt (Triển khai sau Đợt 2)

### 4.1. Hạng mục #6 (`F16-Δ15`): Best-of-N Tournament với Mechanical Winner Selector
- Migration mới `0044+`: `stage_runs.branch` (tái dùng thiết kế `2026-12-26-aegis-parallel-stages-design.md` §5).
- `x-aegis.bestOf: 1..3` + `practiceClone: true` → chạy N clone độc lập (`wi_<id>/attempt-1..N`) với prompt phân kỳ cho attempt `2..N`.
- Chọn bản thắng hoàn toàn cơ học trong Go (không dùng AI judge): `verify.passed == true` → `diff_added` nhỏ nhất → `verify.runtime_ms` nhỏ nhất → promote clone thắng sang `blind_review` và xóa bản thua.

### 4.2. Hạng mục #7 (`F17-Δ32`): Pre-warmed Repo Cache & Warm Pool Activation
- `node-daemon/executors/repo_cache.mjs`: local bare mirror + pre-built deps cache theo repo, vẫn clone độc lập `--no-hardlinks`.
- Kích hoạt `createWarmPool` + kiểm chứng thật `egressBroker.enforceNetworkPolicy` trên Linux Docker/runsc CI.
