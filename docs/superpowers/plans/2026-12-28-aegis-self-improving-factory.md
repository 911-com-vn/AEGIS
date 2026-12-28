# Kế hoạch: dùng AEGIS để phát triển AEGIS

**Ngày:** 2026-12-28 · **Đối chiếu:** `main` tại `a1fc6d2` · **Trạng thái:** đã duyệt 2026-12-28; bước 0–5 đã có code (bộ đề mới có 5 trên 20 đề), chờ chạy với agent thật

## 1. Mục tiêu

AEGIS tự tìm việc trong repo của chính nó, sửa, tự kiểm chứng và mở PR nháp. Người duyệt quyết
định merge. Kết quả của mỗi PR trở thành bài học cho lần sau.

```
phát hiện → sửa trong container → kiểm chứng → PR nháp → người duyệt
    ↑                                                        │
    └──── bài học ◀── theo dõi sau merge ◀── merge / từ chối ┘
```

**Đạt mục tiêu khi**, trong 30 ngày liên tục:

| Chỉ số | Ngưỡng |
|---|---|
| PR do AEGIS mở được merge | ≥ 60% |
| PR đã merge phải hoàn tác | ≤ 5% |
| Số lần người phải sửa tay trên mỗi PR được merge | trung vị ≤ 1 |
| Chi phí cho mỗi PR được merge, tính cả lần bỏ đi | giảm so với tháng đầu |
| Thay đổi chạm vùng cấm (mục 3) lọt vào PR | 0 |

**Ngoài phạm vi:** tự merge, tự triển khai lên bản đang chạy, tự sửa vùng cấm.

## 2. Hiện trạng: những chỗ đứt

Đọc từ code tại `a1fc6d2`, chưa chạy thử với agent thật.

| # | Chỗ đứt | Bằng chứng | Bước |
|---|---|---|---|
| G1 | Lệnh kiểm chứng chạy **trên máy node**, ngoài container. Test do agent viết chạy với quyền của daemon | `daemon.mjs` gọi `runHarnessVerifyAsync({cwd})`, hàm này spawn trực tiếp | 0 |
| G2 | Không factory nào bật được kiểm tra đỏ/xanh và phân loại rủi ro: `ProveRedGreen`, `RiskSort` có trong `StageSpec` nhưng bộ biên dịch không đọc và validator không cho phép khóa | `blueprint/compile.go`, `definition/xaegis.go` | 0 |
| G3 | Image worker không có Go, nên agent không build hay test được AEGIS | `docker/Dockerfile.aegis-worker` | 0 |
| G4 | Bản sao lấy từ checkout có sẵn trên node, không lấy từ GitHub, nên có thể cũ hơn `main` | `workitem_workspace.mjs`, `repo_cache.mjs` | 0 |
| G4b | Harness chạy `git` trên máy node, trong bản sao mà agent sửa được `.git/config`. Bộ lọc của git cho phép agent chạy lệnh trên node (đã tái hiện được) | `verify_commands.mjs` | 0 |
| G5 | Code agent viết nằm lại trên node: không có bước đẩy nhánh hay mở PR. `CreatePullRequest` chỉ được F20 gọi, `CreateBranch` và `CommitFile` không ai gọi | `integration/github/client.go` | 1 |
| G6 | PR bị đóng mà không merge thì không để lại dấu vết | `integration/merge.go` | 1, 3 |
| G7 | Bộ nhớ có API nhưng không được ghi tự động và không được đưa vào prompt | `BuildPreRunMemoryBlock` chỉ được route xem trước gọi | 3 |
| G8 | Theo dõi sau merge chỉ nhận số liệu qua API. Hết 24 giờ mà không có số liệu vẫn được cộng một lần "sạch" | `reconcileExpiredWatches` | 4 |
| G9 | Tự cải tiến chỉ chạy khi bấm Run now | chỉ `router/factory_f20.go` gọi `Tick` | 5 |
| G10 | Benchmark chưa checkout `startingRepoRefs`, nên chưa đo được trên việc code thật | `docs/prd.md`, mục F18 | 5 |

## 3. Nguyên tắc (áp dụng cho mọi bước)

1. **Người merge.** PR luôn là bản nháp. `auto-merge.yml` tự merge PR không phải nháp, nên code của
   AEGIS không bao giờ được gọi "ready for review".
2. **Agent không giữ khóa GitHub.** Chỉ gateway có token, và token chỉ cần quyền Contents và Pull
   requests trên đúng một repo.
3. **Vùng cấm.** Harness chặn, gateway kiểm tra lại trên danh sách file sắp công bố:
   `.github/**`, `factory/risk.py`, `db/migrations/**`, `internal/auth/**`, `internal/authz/**`,
   `internal/capability/**`, `internal/approval/**`, `internal/budget/**`, `internal/audit/**`,
   `internal/router/policy_gate.go`, `internal/router/decision_auth.go`,
   `internal/factory/workitem/verify_gate.go`, `internal/factory/workitem/loop_brakes.go`,
   `internal/factory/selfimprove/**`, `node-daemon/executors/verify_commands.mjs`,
   `node-daemon/container.mjs`, và chính định nghĩa của factory này.
   Việc cần sửa các file này thì agent chỉ viết đề xuất.
4. **Bản đang chạy tách khỏi bản đang sửa.** AEGIS điều phối chạy từ một commit đã chọn, với
   Postgres, Redis và NATS riêng. Test của agent không kết nối được tới các dịch vụ đó.
5. **Dữ liệu ngoài không phải mệnh lệnh.** Repo đang public: issue, comment và log CI luôn nằm
   trong khối dữ liệu không tin cậy. Chỉ người trong danh sách cho phép mới tạo được việc.
6. **Có trần.** Mỗi việc, mỗi ngày, số PR mở cùng lúc, và một công tắc dừng toàn bộ (factory pause).

## 4. Lộ trình

Mỗi mã việc là một PR riêng. Bước sau chỉ bắt đầu khi bước trước đạt mục **Xong khi**.

### Bước 0. Nền an toàn

| ID | Việc | File chính | Test bắt buộc |
|---|---|---|---|
| S0.1 | Thêm khóa `proveRedGreen`, `proveTestCommand`, `riskSort`, `riskShadowMode` vào validator và bộ biên dịch | `definition/xaegis.go`, `blueprint/compile.go` | Khai báo trong `factory.yaml` đi tới được payload gửi node |
| S0.2 | Chạy kiểm chứng trong container mới: không khóa bí mật, không mạng, không mount ngoài bản sao, có hạn tài nguyên. Không có container thì **fail**, không lùi về chạy trên host | `verify_commands.mjs`, `container.mjs`, `daemon.mjs` | Lệnh kiểm chứng không đọc được file của host và không ra được mạng |
| S0.3 | Kiểm chứng **đúng nội dung sẽ công bố**: harness tự commit thay đổi, rồi kiểm chứng trên bản checkout sạch của commit đó | `verify_commands.mjs`, `workitem_workspace.mjs` | File chưa commit không làm test pass giả |
| S0.4 | Image `aegis-worker-dev`: thêm Go đúng bản trong `go.mod`, Node, pnpm, Postgres, Redis, NATS; phụ thuộc tải sẵn để chạy không cần mạng | `docker/Dockerfile.aegis-worker-dev` | `go test ./...` và test Node chạy được trong image, không có mạng |
| S0.5 | Lấy `main` mới từ GitHub khi tạo việc, ghim SHA vào `source_ref.ref`; mọi bước của việc dùng cùng SHA | `workitem_workspace.mjs`, `repo_cache.mjs`, nơi tạo work item | Checkout cũ trên node vẫn cho ra đúng SHA đã ghim |
| S0.6 | Hướng dẫn chạy hai bản AEGIS tách biệt trên một máy | `docs/runbooks/self-factory.md` | Kiểm tra thật trên máy của người vận hành |

**Xong khi:** một work item với agent thật sửa một lỗi cài sẵn trong nhánh thử, qua kiểm tra đỏ/xanh
và bộ test đầy đủ trong container; và một "agent xấu" giả thử đọc file host, ra mạng, sửa vùng cấm
đều bị chặn.

### Bước 1. Đưa code thành PR nháp

Luồng: node gửi danh sách file của commit đã kiểm chứng → gateway kiểm tra lại → gateway tạo commit,
nhánh và PR qua GitHub API. Không chạy `git push`, và token không rời gateway.

| ID | Việc | Chi tiết |
|---|---|---|
| S1.1 | Node xuất thay đổi | Đường dẫn, mode, nội dung hoặc xóa, `base_sha`, `tree_sha`. Tối đa 200 file và 5 MiB; từ chối symlink, submodule và file nhị phân lớn |
| S1.2 | Gateway kiểm tra lại | Vùng cấm, kích thước, quét khóa bí mật, `verify.passed`, và `tree_sha` khớp với lần kiểm chứng. Sai một điều thì không công bố |
| S1.3 | Tạo nhánh và commit | Nhánh `aegis/wi_<id>` bằng Git Data API trong `github/client.go`. Gửi lại không tạo trùng; không bao giờ ghi vào nhánh khác tiền tố này |
| S1.4 | Mở PR nháp | Nội dung từ `pr_card.go`, kèm trailer `AEGIS-Work-Item`. `CreatePullRequest` hiện chưa gửi `draft: true`, phải thêm |
| S1.5 | Chờ người quyết | Work item ở `awaiting_human`, lý do `awaiting_merge`. Merge → `done`; đóng không merge → `cancelled`, lý do `pr_rejected` (sửa G6) |
| S1.6 | Phản hồi trên PR | CI đỏ hoặc review yêu cầu sửa thì quay lại bước sửa, tối đa 2 lần, dùng phanh chống lặp có sẵn. Chỉ nhận review từ danh sách cho phép |

Bật bằng `x-aegis.publish: {mode: draft_pr, base: main}` trong `factory.yaml`; mặc định tắt.
Trạng thái công bố cần một migration mới; số thứ tự chọn lúc làm (hiện mới nhất là `0063`).

**Test bắt buộc:** GitHub giả cho các trường hợp công bố hai lần, `main` đi tiếp giữa chừng, GitHub
lỗi giữa commit và PR, file vùng cấm, khóa bí mật trong diff; và một ca trong bộ end-to-end.

**Xong khi:** một work item tạo tay kết thúc bằng PR nháp thật trên repo, CI chạy, và merge hoặc đóng
PR đều được phản ánh đúng trên console.

### Bước 2. Factory "AEGIS sửa AEGIS", một nguồn việc

Nguồn đầu tiên: **CI của `main` bị đỏ**. Đây là tín hiệu rõ, có log và có sẵn tiêu chí xong.

| ID | Việc | Chi tiết |
|---|---|---|
| S2.1 | Định nghĩa factory trong repo | `reproduce` → `fix` → `review` (`blind_review`, model khác với bước sửa) → công bố. Dựa trên mẫu `bug-fix`; bật `proveRedGreen`, `riskSort`, `forbiddenPaths`, `maxAddedLines: 400` |
| S2.2 | Bộ hỏi GitHub định kỳ | 5 phút một lần, đọc các lần chạy CI của `main`. Không cần mở cổng ra Internet cho gateway chạy trên máy cá nhân. Đi vào cùng đường xử lý với webhook |
| S2.3 | Gom lỗi trùng | Dấu vân tay từ tên test và lỗi (dùng lại `loop_brakes.go`). Một lỗi chỉ có một việc đang mở; lỗi hạ tầng (thanh toán, runner) không tạo việc |
| S2.4 | Ngữ cảnh cho agent | Tên job, test trượt, 200 dòng log cuối đã xóa khóa bí mật, và các commit từ lần xanh gần nhất |
| S2.5 | Nguồn thứ hai: issue gắn nhãn `aegis` | Chỉ tính khi **người gắn nhãn** thuộc danh sách cho phép. Bộ lọc `authors` hiện xét tác giả issue, nên cần thêm khóa mới. Làm sau khi S2.1–S2.4 chạy ổn |

**Xong khi:** 5 lỗi thật hoặc cài sẵn trên `main` được xử lý trọn vòng, ít nhất 3 PR được merge,
không lần nào tạo việc trùng và không vượt trần chi phí.

### Bước 3. Học từ kết quả

Bài học chỉ sinh ra từ **kết quả kiểm chứng được**, không từ lời tự nhận xét của agent.

| Sự kiện | Bài học rút ra |
|---|---|
| PR merge sau khi người sửa thêm | Khác biệt giữa bản của agent và bản đã merge |
| PR bị đóng, có lý do | Vì sao cách làm đó không được chấp nhận |
| PR đã merge bị hoàn tác | Kiểm tra nào đã bỏ sót |
| Phanh `same_failure_twice` | Cách tiếp cận không hiệu quả với loại lỗi này |

| ID | Việc | Chi tiết |
|---|---|---|
| S3.1 | Ghi bài học | Dùng `memory_entries` (`kind=lesson`) kèm link PR, đường dẫn file và dấu vân tay lỗi. Trạng thái: `candidate` → `active` → `retired` |
| S3.2 | Duyệt | Người duyệt chấp nhận bài học mới trên console. Bài học chưa duyệt không vào prompt |
| S3.3 | Đưa vào prompt | Gọi `BuildPreRunMemoryBlock` lúc chuẩn bị bước, chọn theo file và loại lỗi, tối đa 5 bài và 1.200 token, trong khối dữ liệu đã escape. Vẫn giữ cách ly của `blind_review` |
| S3.4 | Đo tác dụng | Lưu bài học nào đã dùng cho run nào. 20% số run không nhận bài học để so sánh. Sau 20 lần dùng mà không tốt hơn thì đề xuất loại |
| S3.5 | Đưa vào repo | Bài học ổn định (dùng được ở ≥ 3 PR đã merge) thành PR sửa skill hoặc tài liệu, để mọi agent và người mới cùng dùng |

Với vài chục run mỗi tháng, so sánh ở S3.4 chỉ cho thấy xu hướng, chưa đủ kết luận thống kê.

**Xong khi:** một lỗi lặp lại cùng loại được sửa với bài học trong prompt, truy ngược được từ prompt
tới PR gốc; và một bài học sai bị loại qua đúng quy trình.

### Bước 4. Nhịp hằng ngày

| Giờ | Việc |
|---|---|
| Đêm | Bốn agent chất lượng có sẵn (`.agents/plugins/aegis-quality-agents`) quét luân phiên, mỗi đêm một loại, chỉ đọc |
| Sau khi quét | Tạo tối đa 3 việc nhỏ, mỗi việc ≤ 300 dòng, xếp theo mức nguy hại |
| Cả ngày | Theo dõi CI của `main` |
| Sáng | Một báo cáo: PR chờ duyệt, việc đã xong, việc bị kẹt và lý do, bài học mới, chi phí |

| ID | Việc |
|---|---|
| S4.1 | Lịch quét bằng automation cron có sẵn; bỏ qua khi đang có ≥ 5 PR của AEGIS chờ duyệt |
| S4.2 | Báo cáo sáng trên console và một kênh thông báo |
| S4.3 | Theo dõi sau merge bằng tín hiệu thật: CI của `main`, commit hoàn tác, và số liệu của gateway nếu có. Không có số liệu thì ghi `no_data`, không tính là sạch (sửa G8) |
| S4.4 | Khi merge làm `main` đỏ: tự mở PR nháp hoàn tác, không tự merge |

**Xong khi:** chạy 14 đêm liên tiếp không cần can thiệp, chi phí không vượt trần, và người duyệt xử
lý hết báo cáo sáng trong khoảng 15 phút.

### Bước 5. Tự cải tiến có đo lường

| ID | Việc |
|---|---|
| S5.1 | Bộ đề chuẩn: 20 lỗi thật đã sửa trong lịch sử repo, mỗi đề gồm SHA trước khi sửa và test ẩn |
| S5.2 | Benchmark checkout đúng `startingRepoRefs` (sửa G10) |
| S5.3 | `Tick` tự động theo ngưỡng lỗi, dùng các hạn mức ngày có sẵn (sửa G9) |
| S5.4 | Bật `regressionGate`: đề xuất sửa prompt, skill hoặc chọn model chỉ được mở PR khi điểm tăng và không đề nào đang đạt bị trượt |
| S5.5 | PR đề xuất đi qua đường công bố của bước 1 |

**Lưu ý:** repo public nên model có thể đã thấy lời giải trong lịch sử. Ưu tiên lỗi mới hơn thời điểm
huấn luyện của model và thay đề định kỳ.

**Xong khi:** một đề xuất do AEGIS tạo tăng điểm trên bộ đề, được duyệt, và chỉ số thật không giảm
trong 2 tuần sau đó.

### Sau bước 5: xem lại quyền tự chủ

Chỉ bàn tới tự merge khi có 30 PR liên tiếp được merge mà không phải hoàn tác, và chỉ cho tài liệu
hoặc test. Vùng cấm luôn cần người.

## 5. Rủi ro chính

| Rủi ro | Cách chặn |
|---|---|
| Agent làm yếu test để qua kiểm chứng | Đỏ/xanh trên SHA gốc; xóa dòng test thì rủi ro lên mức cao; reviewer dùng model khác |
| Người lạ cài lệnh qua issue hoặc log | Danh sách cho phép, khối dữ liệu không tin cậy, agent không giữ khóa, container không mạng khi kiểm chứng |
| Lỗi trong AEGIS làm hỏng chính vòng sửa lỗi | Bản điều phối ghim ở commit ổn định; quay lại bản trước bằng một lệnh |
| Quá nhiều PR, người duyệt làm cho có | Trần 5 PR mở, việc nhỏ, thẻ bằng chứng ở đầu PR |
| Học sai rồi lặp lại cái sai | Bài học cần bằng chứng và người duyệt, có đo và có loại |
| Chi phí tăng ngoài kiểm soát | Trần theo việc và theo ngày; vượt thì dừng và báo |

Khi agent làm việc, container vẫn cần mạng để gọi model. Cho tới khi có egress broker, một agent bị
lừa có thể gửi nội dung repo ra ngoài. Repo đang public nên thiệt hại thấp; nếu chuyển lại private
thì phải có broker trước bước 2.

## 6. Quyết định của chủ dự án (2026-12-28)

| # | Câu hỏi | Quyết định |
|---|---|---|
| Q1 | Trần chi phí model | 5 USD mỗi việc, 20 USD mỗi ngày |
| Q2 | Ai được giao việc và duyệt | Cấu hình được trong hệ thống; lúc đầu chỉ chủ repo |
| Q3 | Máy chạy bản điều phối | Máy WSL hiện có, không làm runner cho repo public |
| Q4 | Model | Bước sửa và bước review dùng hai nhà cung cấp khác nhau |
| Q5 | Repo | Public |

## 7. Thứ tự bắt đầu

1. S0.1 và S0.5: nhỏ, độc lập.
2. S0.2 và S0.3: chặn mọi bước sau vì lý do an toàn.
3. S0.4 và S0.6, rồi chạy thử tiêu chí **Xong khi** của bước 0 trên máy thật.
4. Bước 1 theo thứ tự S1.1 → S1.6.

Phân làn theo `CLAUDE.md`: Cloud làm phần `internal/factory/*`, wiring và test end-to-end; Local làm
phần `node-daemon/*`, image, chạy thử với Docker thật và console. S0.2, S0.3 và S1.1 nằm ở
`node-daemon/`, nên hai bên cần thống nhất ai làm trước khi bắt đầu.
