# QA Acceptance Plan — F18 / F19 / F20

> **Ngày lập:** 2026-12-22 (17:45 +07) · **Vai trò:** QA Tester
> **Chuẩn tham chiếu:** specs F18/F19/F20 bản cập nhật 22/12 (commit `c5741c6`), `2026-12-21-aegis-software-factory-spec-index.md`, `docs/architecture/load-bearing-rules.md` (R1–R32), Security Review F18–F20.
> **Trạng thái tại thời điểm lập:** các lane F18/F19/F20 đang triển khai dở (chưa có verdict). Tài liệu này là checklist nghiệm thu độc lập + cổng kiểm tra tĩnh `tests/qa/f18_f20_contract_gate.mjs`; **không** thay thế test của lane và **không** sửa code production.

## 1. Mục tiêu & phạm vi

- Xác nhận từng hạng mục acceptance criteria của F18 (§9), F19 (§9), F20 (§11) và các luật tải trọng mới **R23–R29, R31, R32** bằng bằng chứng chạy được (command + exit code + output), không chỉ đọc code.
- Kiểm tra riêng các bổ sung 22/12: **B6** deterministic evaluator, **B7** `tasks/promote`, **B8** Candidate Diff Mode + Practice Clone (F18); **D19.9** outbound redaction/attribution, **D19.10** DB admission control/session attribution (F19); **D9** regression gate, **D10** full-harness `harness_components` (F20).
- Không chạy lại các đề xuất/đánh giá thiết kế (Research Desk) hay security review (Security Reviewer). QA chỉ đối chiếu findings bảo mật thành test/kiểm chứng khi có tiêu chí rõ ràng.

## 2. Môi trường & giới hạn đã biết

| Hạng mục | Hiện trạng | Ảnh hưởng |
|---|---|---|
| Go | `C:\Go\bin\go.exe` (1.27.1), không có trong PATH | Dùng full path khi chạy |
| Postgres thật | Không có `AEGIS_TEST_PG` / `AEGIS_PG_DSN` | Test `//go:build integration` / cần DSN tự SKIP; migration chỉ kiểm chứng tĩnh + unit |
| NATS / Redis / Docker | Không có runtime thật trên máy QA | Không kiểm chứng Asynq retry thật, fan-out đa tiến trình, `runsc`/`kata`, practice-clone `DROP DATABASE` thật |
| `-race` | Windows thiếu gcc/mingw64 | Phải chạy trên CI Linux |
| Node | v24.13.1 | Chạy được `node --test`, static gate, vitest nếu có deps |
| Working tree | Nhiều lane ghi song song, không commit/push | Test có thể đỏ tạm thời do WIP — ghi rõ thời điểm chạy, không kết luận sớm |

## 3. Cổng kiểm tra QA (thứ tự chạy)

| Cổng | Nội dung | Cách kiểm | Bắt buộc |
|---|---|---|---|
| G0 | Contract tĩnh: migration 0019–0021, R23–R32 artifacts, x-aegis registry, guardrail R27/R32 | `node tests/qa/f18_f20_contract_gate.mjs` | Có |
| G1 | Build toàn repo | `& 'C:\Go\bin\go.exe' build ./internal/... ./cmd/gateway/... ./cmd/gatewayd/... ./cmd/aegis-cli/...` | Có |
| G2 | Gate luật tải trọng | `node tests/integration/load_bearing_rules_test.mjs` (R1–R22, R23–R32 đều phải trỏ file thật) | Có |
| G3 | Unit + integration Go khả dụng | `go test -count=1 ./internal/factory/... ./internal/automation/... ./internal/router/... ./tests/integration/...` | Có |
| G4 | Authz | `go test -count=1 ./tests/authz/...` (gồm `f20_routes_auth_test.go`, case webhook thiếu chữ ký 401) | Có |
| G5 | Node/daemon | `node --test tests/integration/engine_matrix_test.mjs tests/integration/env_allowlist_test.mjs tests/integration/tool_policy_test.mjs` + `node --check node-daemon/**/*.mjs` liên quan | Có |
| G6 | Console | `npm test` / `vitest` cho `FactoryMetrics.test.tsx`, `FactoryImprovements.test.tsx` (nếu cài được deps) | Có (hoặc ghi BLOCKED) |
| G7 | CI Linux | `go test -race ./...`, `make lint`, `gitnexus detect_changes()` | Bắt buộc trước khi chốt (hiện BLOCKED trên máy Windows) |

## 4. G0 — Contract tĩnh (đã đóng gói trong `tests/qa/f18_f20_contract_gate.mjs`)

### 4.1 Migration (R7)
- [ ] `db/migrations/0019_scorers_benchmarks.sql`: up-only, **1 transaction** (`BEGIN`…`COMMIT`), không `DROP TABLE`/`ROLLBACK`; đủ 5 bảng `scorer_results`, `benchmark_suites`, `benchmark_tasks`, `benchmark_runs`, `benchmark_trials`; có `scorer_results_result_shape` (succeeded ⇔ đủ 3 field; khác succeeded ⇒ 3 field NULL), `scorer_results_dedupe_uq`, `scorer_results_current_uq` partial `WHERE is_current`, `trigger IN ('auto','manual','benchmark')`, `budget_task_id`, `benchmark_runs_idem_uq`, `UNIQUE (benchmark_run_id, task_id, configuration_name, repetition)`.
- [ ] `db/migrations/0020_automation_triggers.sql`: up-only, 1 transaction; `ALTER TABLE automations` thêm `factory_id`, `trigger_spec`, `target_worker`, `target_stage`, `target_overrides`, `definition_snapshot_id`; `trigger_kind` check có `cron|event|webhook`; `integration_deliveries` có `UNIQUE (source, delivery_id)` + `process_status` check; `integration_replies` có `UNIQUE (dedupe_key)` + state check; `automations_factory_name_trigger_uidx`.
- [ ] `db/migrations/0021_self_improvement.sql`: up-only, 1 transaction; 6 bảng `improvement_proposals`, `improvement_failures`, `artifacts`, `factory_pull_requests`, `factory_pr_events`, `metrics_snapshots` + view `v_factory_task_spend` (cột `inference_tenths = spent_cents - runtime_charge_cents`); `improvement_proposals_active_uq` partial unique; `artifacts_locator`; `UNIQUE (repo, number)`; cột D9/D10 `benchmark_run_id`, `eval_summary`, `regression_section`, `harness_components`, `decision_evidence_id`.
- [ ] Không sửa migration cũ: sha256 của `0015_automations.sql`, `0015_run_state_card.sql`, `0016_factories.sql`, `0017_work_items.sql`, `0018_worker_runtime.sql` khớp baseline ghi trong script gate.
- [ ] **Chưa kiểm chứng được ở máy QA:** apply thật 0019→0020→0021 trên Postgres (cần `AEGIS_PG_DSN` + `db/migrations/run.sh`).

### 4.2 Luật tải trọng R23–R29, R31, R32 (`docs/architecture/load-bearing-rules.md` → `Enforced by`)
Gate `load_bearing_rules_test.mjs` yêu cầu **mọi** file được liệt kê tồn tại. Danh sách path bắt buộc:

| Rule | Nội dung kiểm | Artifact bắt buộc |
|---|---|---|
| R23 | Judge advisory/isolated: lỗi/timeout/output sai → `unknown`, 3 field NULL, run/work item không đổi | `tests/integration/f18_scorer_pipeline_test.go` |
| R24 | Judge chỉ tiêu `scor:` budget, trần cứng, không đụng `tsk_` | `tests/integration/f18_scorer_budget_test.go` |
| R25 | Benchmark trial thật qua `queue.Enqueue`, ≤ `max_parallel`, repo pin 40-hex, `unknown` báo riêng | `tests/integration/f18_benchmark_test.go` |
| R26 | Webhook verify raw body, idempotent `(source, delivery_id)`, fan-out mọi automation, chỉ `merged=true` → `done` | `f19_webhook_signature_test.go`, `f19_webhook_idempotency_test.go`, `f19_automation_fanout_test.go`, `f19_merge_notification_test.go` (cùng `tests/integration/`) |
| R27 | Self-improvement không gọi apply/sync/merge; mọi proposal có `## Regressions addressed` + link từng `scor_` | `tests/integration/f20_self_improvement_test.go` |
| R28 | Metrics chỉ đọc tiền từ `task_budget`; không cộng lại `scorer_results.cost_tenths` / `benchmark_runs.*_cost_tenths` | `tests/integration/f20_metrics_test.go` |
| R29 | Artifact content sau auth + workspace scope, `nosniff`, MIME allowlist, 410 sau revoke | `tests/integration/f20_artifacts_test.go`, `tests/integration/f20_routes_auth_test.go` |
| R31 | Regression gate bật: fail → `regression_gate_failed`, không mở PR/proposal | `tests/integration/f20_self_improvement_test.go` |
| R32 | Reply outbound qua `internal/redact` + attribution headers; mọi tx ghi F19 set `application_name` + `aegis.authority_chain` dưới fan-out admission control | `tests/integration/f19_reply_egress_redaction_test.go`, `tests/integration/f19_db_admission_control_test.go` |
| R30 | (F17, không hồi quy) broker không lộ API key thật, isolation không hạ âm thầm | `tests/integration/worker_egress_broker_test.go` |

> **Lưu ý cho lead:** R32 và R26 trong bảng rules trỏ tới tên file khác với §8 test plan F19 (`webhook_github_intake_test.go`…). Vì `load_bearing_rules_test.mjs` so khớp chính xác path, phải tạo đúng các file mà bảng rules đang ghi (hoặc cập nhật cả hai nơi cho khớp).

### 4.3 Registry `x-aegis` (F15 validator — Bug Fixer đang đồng bộ)
- [ ] Factory keys: `judgeDefaults`, `evaluation`, `metrics`, `selfImprovement`, `scorerBudget`; scorer keys: `judge`, `selfImprovement` (boolean), `evaluator` (object `{mode, rules[]}` theo hợp đồng lane F18/F15 đang đồng bộ — xem điểm chốt bên dưới); `selfImprovement`: `mode`, `failedRunThreshold`, `reviewerType`, `reviewerEmails`, `budgetUSD`, `regressionGate`; `evaluation`: `scorerBudgetUsd`, `benchmarkBudgetUsd`, `maxParallel`, `practiceClone`; `regressionGate`: `enabled`, `suiteSlug`, `maxCandidates`, `minScoreDelta`, `maxRegressions`, `evalBudgetUSD`; `metrics`: `platformHourlyRateUSD`, `agentLogins`; `practiceClone`: `enabled`, `templateDb`.
- [ ] Negative case: key lạ vẫn `E0303_XAEGIS_UNKNOWN_KEY`; sai kiểu/enum → `E0304_EXTENSION_SHAPE` hoặc mã `self_improvement.*`; `regressionGate.suiteSlug` không có trong `benchmarks/` bị reject.
- [ ] **Điểm cần lead chốt (QA finding):** spec F18 §4.1/B6/AC ghi `x-aegis.evaluator: deterministic` (scalar) + `rules[]` ngang cấp; trong khi lane F18 + Bug Fixer đang dùng object `x-aegis.evaluator: {mode: llm|deterministic, rules: [...]}`. Hai shape không tương thích — phải chốt 1 shape, ghi rõ trong spec và có test validation cho cả positive/negative. Nếu chọn object, cập nhật câu chữ AC "Deterministic rubric" tránh gây hiểu nhầm.

## 5. F18 — Scorers + Benchmarks

### 5.1 Validation & contract definition
- [ ] Fixture hợp lệ từ spec pass; negative: `labels<2`/trùng/không có label pass hoặc fail → `E0512`; target 0 hoặc 2 → `E0511`; stage không có trong blueprint → `E0406`; extra top-level ngoài `x-` bị reject; `scopeMode` sai giá trị; `tasks[]` thiếu/thừa file → `E0407`; SHA không đúng 40-hex → `E0514`; config trùng tên/không override → `E0530`; `model`+`harness` cùng lúc → `E0509`; `x-aegis.branch` + override → `E0531`; rubric rỗng không `extends` → `E0532`; `E0527` harness không map được; thiếu budget hết chain → warning `W0305`.
- [ ] Judge resolution đủ 4 nguồn ưu tiên (scorer.x-aegis.judge → factory.judgeDefaults → scorer.model/scorerDefaults.model + default route → route trùng model); unresolved ⇒ `judge.resolved=false`, auto skip, manual 422 `judge_unresolved`.
- [ ] `x-aegis.selfImprovement` trên scorer phải boolean; `scorer_results` ghi `definition_snapshot_id` + `scorer_sha256` từ snapshot bất biến.

### 5.2 Auto-scoring, budget, idempotency (R23, R24)
- [ ] Terminal run → đúng 1 current result; sampling FNV1a64 deterministic (`bucket < round(rate*100)`), 0 tắt, 100 luôn; manual/bỏ qua sampling; benchmark trial không auto-sample.
- [ ] `classification/score/passed` map đúng label + `passed = score >= passingScore` (biên bằng nhau = pass); `unknown` có 3 field NULL.
- [ ] Retry ≤3; 429/5xx/timeout retryable; 401/403 non-retryable → `judge_auth`; output sai → `judge_invalid_output`; hết retry → `unknown`; run state + `work_item_events` không đổi (assert trực tiếp).
- [ ] Judge không dùng `DispatchTask`; `budget_task_id` bắt đầu `scor:`; `SetLimit` trước khi gọi; hết budget → `unknown` `budget_exhausted`, không gọi judge; post-call vượt trần giữ `succeeded` + `budget_error='exceeded'`; `tsk_` spent unchanged.
- [ ] Redelivery/idempotency: `dedupe_key` unique, 1 row/1 charge; claim `attempt < 3`; lease hết hạn re-enqueue; `eval:tick` backstop quét terminal chưa có result.
- [ ] Prompt injection/secret: transcript nằm trong delimiter data-untrusted; scrub secret trước khi gọi provider ngoài; cắt token ≤ `max_input_tokens`; judge không tool.

### 5.3 Benchmark (R25) + bổ sung B6/B7/B8
- [ ] `SyncBenchmarks(snapshot)` idempotent theo `(definition_snapshot_id, suite_slug)`; launch tạo `benchmark_runs` + toàn bộ trials trong 1 tx; idempotent replay 200 `idempotent_replay`; cùng key khác params → 409 `idempotency_conflict`.
- [ ] Mỗi trial là run thật qua `queue.Enqueue`/`DispatchTask`, `source='benchmark'`, `idempotency_key='trial:<trial_id>'`; song song ≤ `max_parallel`; repo pin đúng 40-hex; trial fail không chặn trial khác; trial `blocked` vẫn chấm evidence; cancel đúng states.
- [ ] Report: `pass_rate`/`avg_score` chỉ trên `succeeded`; `unknown` đếm riêng không impute; cost từ `task_budget` là nguồn thật; `trials` tối đa 200/trang + `trials_next_cursor`.
- [ ] **B6:** deterministic evaluator chạy 0 token (`cost_tenths=0`), hỗ trợ đủ `regex_match`, `json_schema`, `exit_code`, `required_artifact`, kết quả vẫn map label/passingScore; không gọi judge route.
- [ ] **B7:** `POST .../tasks/promote` (human-only): trích trace thất bại, redact secret, pin đúng 40-hex SHA, trả `draft_success_criteria`; **không** sửa snapshot active.
- [ ] **B8:** `candidate_definition_snapshot_id`/`proposal_id` trả `delta` (`pass_rate_delta`, `avg_score_delta`, `cost_delta_tenths`, `duration_delta_ms`) + `regressions[]` (task pass baseline → fail candidate); practiceClone bật tạo DB tạm per trial + luôn dọn sau terminal kể cả fail/cancel → chỉ kiểm được unit/fake trên máy QA, runtime thật cần Postgres.

### 5.4 API routes & auth (F18)
- [ ] Đủ 5 route anchor + tối thiểu route bổ sung B4/B7 nếu đã nhận: `GET /api/v1/factories/{id}/scorers`, `GET /api/v1/scorers/{slug}/results`, `GET /api/v1/factories/{id}/benchmarks`, `POST /api/v1/factories/{id}/benchmarks/{suite}/runs`, `GET /api/v1/benchmarks/runs/{id}`, `POST /api/v1/scorers/{slug}/results`, `POST /api/v1/benchmarks/runs/{id}/cancel`, `POST /api/v1/factories/{id}/benchmarks/{suite}/tasks/promote`.
- [ ] Auth 401 anonymous; cross-workspace 404 (không lộ resource); validate 400/422; pagination; audit `scorer.evaluated`, `benchmark.run.*`; không thêm MCP tool (R13 tests vẫn xanh); `GET .../scorers` không lộ secret/env.

## 6. F19 — Integrations + Automations

### 6.1 Webhook ingress & idempotency (R26)
- [ ] `POST /api/v1/webhooks/{source}` đọc raw body trước khi parse; max 1 MiB → 413 `payload_too_large`; verify GitHub `X-Hub-Signature-256`, Linear `Linear-Signature` + timestamp ≤60s, Slack `v0` + timestamp ≤300s, custom token/url-token/signature; thiếu chữ ký 401 `missing_signature`, sai 401 `bad_signature` + delivery `rejected` `signature_ok=false` payload NULL; secret thiếu 503 `secret_unconfigured` (fail closed).
- [ ] Route F5 `POST /api/v1/webhooks/approvals` **không bị shadow**; `source=approvals` trả 404 `unknown_source`; Slack `url_verification` → 200 challenge; GitHub `ping` → 200 pong.
- [ ] Delivery: unique `(source, delivery_id)`; replay → 200 `duplicate`, 0 work item mới; bản cũ `failed` + `attempts<3` re-enqueue; mới → 202 + Asynq `integration:deliver` max retry 3; workspace resolution đúng 1 / nhiều → 409 `ambiguous_workspace`; sai factory/workspace → 404.
- [ ] Secret resolution 3 nguồn (secrets file → env built-in → env `AEGIS_SECRET_<secretName>`), hot-reload TTL 30s; `GET integrations` chỉ trả `secret_configured: bool`, không lộ value; delivery ledger bỏ `payload`, `include_payload=true` chỉ admin + đã redact.

### 6.2 Normalize / Filter / Fan-out / Materialize / Cron (R26, D19.2, D19.4)
- [ ] Adapter GitHub/Linear/Slack + custom normalize fixture → canonical event; `pull_request.closed` + merged → `pull_request_merged`, merged=false → `pull_request_closed`; event lạ/provider khác trả `not_implemented` rõ ràng.
- [ ] Filter matrix §5.3: AND giữa key, plain list = in, `{in}`, `{not_in}`, `{exists}`, `payload.contains` case-sensitive, wildcard rỗng, `skip_bots` all/self/none (mặc định all, bot check trước filter), `labels` issue_labeled khác nhãn hiện tại, keywords substring case-insensitive, key/operator/provider-event lạ bị từ chối khi validate (`unknown_filter_key`, `bad_matcher`, `unsupported_event`, `conflicting_matcher`).
- [ ] 1 event match 2 automation → 2 work item, 2 run, sort ổn định theo `automation_id`, idempotency key `delivery:<dlv_id>:<automation_id>`; không match → `ignored`, 0 work item, 0 run; `source_ref` mang đủ attribution `automation_id/automation_name/trigger_index/delivery_id`.
- [ ] Materialize từ snapshot lúc apply: `trigger_index`, upsert, hàng biến mất → `enabled=false` (không xoá); legacy interval F13 không đổi; `target_worker` → stage đầu tiên theo document order, không có → lỗi validate `automation_worker_no_stage`.
- [ ] Cron UTC: `CronTick` 2 gateway instance cùng tick → 1 fire (Redis lock + DB `last_occurrence` backstop); tick trễ bỏ qua, không bù; `next_due_at` chỉ có cho cron; `/api/v1/automations*` F13 giữ nguyên contract.

### 6.3 Reply, Merge, Routes, MCP, D19.9/D19.10 (R32)
- [ ] Reply outbox: map event → kind (`created→ack`, `stage.completed→progress`, `gate.opened→question`, `work_item.completed→result`, `failed→error`, `cancelled→result`); dedupe `wi:<id>:<seq>:<kind>`; retry 5xx/429 backoff, 4xx permanent; reply lỗi không chặn transition; chỉ `github|linear|slack` reply, còn lại `skipped`.
- [ ] **D19.9/R32:** trước khi gọi `Adapter.Reply` body qua `internal/redact` (test secret/PII không rò); gắn metadata/header `X-AEGIS-Work-Item`, `X-AEGIS-Authority-Chain-Hash`; kiểm bằng test outbound + adapter spy.
- [ ] **D19.10/R32:** semaphore `AEGIS_INTEGRATION_MAX_CONCURRENT_FANOUT` (default 20) theo workspace, vượt ngưỡng defer/re-enqueue (không drop); mọi tx ghi F19 set `SET LOCAL application_name='aegis:f19:<source>:<id>'`, `SET LOCAL aegis.authority_chain`, `statement_timeout=AEGIS_INTEGRATION_DB_TIMEOUT_MS` — kiểm bằng fake/pgxmock hoặc test Postgres thật.
- [ ] Merge notification: resolve work item theo thứ tự `pr_link` artifact → branch `aegis/wi_<id>` → trailer `AEGIS-Work-Item:` → `source='github'` + repo/number hoặc `result.pr_url`; đúng 1 → `OnMergeNotification` → `done` + `work_item.completed{reason:"merge_notified"}` + cancel run/gates + audit; nhiều candidate → `ignored` + `ambiguous_work_item`; merged=false/đã done → no-op; không code nào gọi merge API.
- [ ] Routes: `GET /api/v1/factories/{id}/automations`, `/integrations`, `/integrations/deliveries`, `POST .../automations/{id}/fire` (synthetic manual id, 404 ngoài factory, 409 disabled); `POST /api/v1/factories/{id}/work-items` contract F16 (body ≤64KiB, title ≤200, `source_ref` object, replay 200, thiếu budget 400, closed 409); 5 MCP tool visible trong `tools/list` + PolicyGate deny 403 / ask 202 / allow chạy, workspace từ principal không từ args; `hand_back` state matrix.
- [ ] Retention job `integration:retention`: xoá theo `AEGIS_INTEGRATION_RETENTION_DAYS` (default 30), giữ `signature_ok=false` ≥7 ngày; audit events `integration.webhook.received`, `integration.delivery.*`, `integration.reply.*`, `automation.fire`, `factory.work_item.merged` + Prometheus counters.

## 7. F20 — Self-improvement + Metrics + Artifacts

### 7.1 Validation & eligibility (AC1, AC2, AC6, R27, R31)
- [ ] `x-aegis.selfImprovement`: enum/range `failedRunThreshold∈[1,50]`, `reviewerType∈{admins,team,custom,none}`, `reviewerEmails` chỉ khi `custom` + đúng cú pháp, `mode=definition_pr` cần git-backed + GitHub integration, `budgetUSD`, `regressionGate` (`enabled=true` ⇒ `suiteSlug` tồn tại trong `benchmarks/`, `maxCandidates∈[1,3]`, `maxRegressions>=0`); mã lỗi `self_improvement.*`; definition không có `x-aegis` vẫn validate + chạy default.
- [ ] Eligibility chỉ `scorer_results` `is_current` + `status='succeeded'` + `passed=false` của scorer opt-in `x-aegis.selfImprovement: true`; ngưỡng 25 (default) / oldest > 7 ngày / manual; `worker_slug NULL` gom vào `_task`; claim tối đa 50 failure cũ nhất; partial unique chặn proposal trùng active.
- [ ] Tick lại không tạo trùng; reject/failed/expired/cancelled release failure → tick sau gom lại; `accepted` giữ claim; cooldown sau reject nếu có phải xác định rõ (spec đề xuất, không bắt buộc).
- [ ] Follow-up run: `DispatchTask` đúng 1 lần qua `queue.Enqueue` (`TaskID='imp:'+id`, `Lane='slow'`, `Context.kind='self_improvement'`, budget `imp:` set trước enqueue); không tạo `wi_`; node-daemon `self_improve.mjs` được route theo `Context.kind`, giữ container envelope + model/engine từ agent.md → factory fallback; hết budget → `failed` `budget_exhausted`, không vượt cap.

### 7.2 Proposal, reviewer, regression gate (AC4, AC5, AC12; R27, R31)
- [ ] `console_proposal`: tạo `capability.Approval{Action:'factory.improvement', RiskClass:'write.shared', TTL 14 ngày}`; approve → `accepted`, deny → `rejected`; `reviewer_not_eligible` 403 ngoài pool; agent không tự duyệt; `accepted` **không đổi** định nghĩa (so sha trước/sau); ghi `decision_evidence_id='dev_...'` + audit `self_improvement.reviewed`.
- [ ] `definition_pr`: gọi adapter F19 `CreatePullRequest` + `RequestReviewers` (1 reviewer từ pool, crypto/rand seed injectable; không map được → audit `reviewer_unresolved`, không chặn); body chứa `proposal_md`, `eval_comparison_md` (khi gate bật), `regression_section`, `AEGIS-Improvement: imp_...`; không gọi merge/apply/sync; degrade sang `console_proposal` khi integration/repo mất, audit `degraded`.
- [ ] `## Regressions addressed`: heading đúng chữ, renderer deterministic, mỗi `scorer_result_id` trong `improvement_failures` xuất hiện ≥1 lần, số dòng khớp `failure_count`, link `scor_...`; có trong PR body + `improvement_proposals.regression_section`.
- [ ] **D9/R31/AC12:** `regressionGate.enabled=true` → proposal qua `evaluating`, gọi F18 Candidate Diff Benchmark (`suiteSlug`, baseline vs candidate, ≤`maxCandidates`, trần `evalBudgetUSD`); fail (`score_delta < minScoreDelta` hoặc `len(regressions) > maxRegressions`) → `failed`, `failure_reason='regression_gate_failed'`, release failures, audit `self_improvement.regression_gate_failed`, **không** mở PR/proposal; pass → thêm `## Evaluation comparison (Before vs After)` (score, pass rate, cost, latency, regressions = 0) + lưu `benchmark_run_id`/`eval_summary`.
- [ ] **D10:** `harness_components` / `harness_components_changed` chỉ nhận giá trị `prompt|skill|router|tool_config|app_code`; `self-improvement/agent.md` guidance phủ đủ 5 nhóm; schema `aegis.improvement_result.v1` validate.
- [ ] Webhook hook: `pull_request_merged` → `accepted`; `pull_request_closed` merged=false → `rejected`; replay idempotent.

### 7.3 Metrics (AC3, AC7, AC8; R28)
- [ ] Golden fixture §5.1: Spend (total/inference/compute/platform/background/agent_hours + series); Efficiency (`cost_per_merged_pr_usd` A/M, `M=0 → null`, `prs_merged_per_usd_1k`, `agent_hours_per_merged_pr`); Productivity (`prs_opened/shipped/abandoned`, median first human review wait, DORA 4 chặng medians, `revert_rate`); Scorers (weighted pass rate trên `is_current`+`succeeded`, `by_scorer`, `lowest_scorer`, `improving_scorers`); Autonomy (dedupe human touchpoint, bỏ bot/agent, không đếm approval audit 2 lần); Adoption (`factory_share_of_merged_prs`, `complete=false` khi thiếu coverage); Self-improvement counters + `merge_rate`, `regression_gate_pass_rate`, `avg_score_gain`.
- [ ] **R28:** mọi tiền từ `task_budget`; `inference = spent - runtime_charge`; không cộng `scorer_results.cost_tenths` hay `benchmark_runs.*_cost_tenths`; golden `TestMetricsSingleSource` chặn double-count; background `scor:%`/`imp:%`/benchmark đã nằm trong total.
- [ ] Window `[from,to)` UTC, max 366 ngày (`metrics.range_too_large`), `from>to` → 400 `metrics.bad_range`; metric không xác định = `null` + `coverage.notes` (không bịa 0); snapshot TTL 15 phút, `refresh=1` bypass + throttle 60s → 429 `metrics.refresh_throttled`; upsert key `(factory_id, granularity, window_from, window_to)`; hourly rollup + giữ 90 ngày.
- [ ] PR projection idempotent theo `dedupe_key`; replay từ `integration_deliveries`; `actor_type`: bot (`[bot]`/type Bot), agent (`agentLogins`), còn lại human; `first_human_review_at` bỏ bot/agent; revert detection (`Revert "..."` / `This reverts commit`).

### 7.4 Artifacts & Preview (AC9, R29)
- [ ] Upload multipart + JSON link/text: 6 kind đúng rule (`plan|screenshot|recording|report|pr_link|preview_url`), locator check, `work_item_id` khác factory → 400 `artifact.work_item_mismatch`; `Idempotency-Key` trùng → 200 artifact cũ; sha256 dedupe; ≤50 MiB (text/json ≤1 MiB) → 413 `artifact.too_large`.
- [ ] MIME: không tin header client, sniff + allowlist theo kind; `text/html`, `image/svg+xml`, script → 415 `artifact.unsupported_media_type`; text (`plan`,`report` md) qua `internal/redact` trước khi lưu (`meta.redacted=true`).
- [ ] Content: chỉ sau auth + workspace scope (R1); cross-workspace 404; `X-Content-Type-Options: nosniff`; `Content-Disposition: attachment` trừ image/video; `Range`; link kind → 302 `url` còn hiệu lực; sau revoke → 410 `artifact.revoked`; creator/admin mới revoke + audit `artifact.revoked`.
- [ ] `pr_link` upload → upsert `factory_pull_requests` idempotent theo `(repo, number)`; `preview_url` chỉ record, `url` chỉ `https://` (hoặc loopback dev), không fetch server-side (chống SSRF); ghi rõ deferred serving F20.1 trong docs.

### 7.5 API, MCP, console (AC10, AC11)
- [ ] Đủ route §7 sau auth bearer + audit: `GET /factories/{id}/metrics`, `GET/POST /factories/{id}/improvements`, `GET /improvements/{id}`, `GET/POST /factories/{id}/artifacts`, `GET /artifacts/{id}`, `GET /artifacts/{id}/content`, `POST /artifacts/{id}/revoke`; anon 401 mọi route mới (`tests/authz/f20_routes_auth_test.go`); cross-workspace 404; factory không tồn tại 404 `factory.not_found`.
- [ ] `POST /factories/{id}/improvements` chỉ admin/owner, body `{trigger:"manual"}` sai → 400 `improvements.bad_request`; không eligible → 200 `{"proposals":[]}`; eligible → 202 `{proposals:[...],run_ids:[...]}`.
- [ ] MCP thêm đúng 2 tool read-only `aegis_factory_metrics`, `aegis_improvement_list`, qua PolicyGate R13 + workspace từ token; không thêm tool ghi artifact/duyệt proposal.
- [ ] Console: `FactoryMetrics.tsx` (6 nhóm + self_improvement, range 7/30/90, `null → —`, hiện `coverage.notes`), `FactoryImprovements.tsx` (list, Run now, Approve/Deny, drawer regression_section + scorer results), route trong `App.tsx`; vitest unit tests có trong repo và chạy được.

## 8. Ma trận truy vết bổ sung 22/12 → test

| Yêu cầu mới | AC / Rule | Test/kiểm chứng bắt buộc |
|---|---|---|
| B6 deterministic evaluator | F18 AC12 | unit `eval/deterministic` (0 token, 4 rule type, map labels) + fixture validation |
| B7 tasks/promote | F18 AC12 | route test human-only, redact secret, 40-hex SHA, không sửa snapshot active |
| B8 Candidate Diff + Practice Clone | F18 AC12, R31 | `f18_benchmark_test.go` (delta/regressions) + unit cleanup on failed/cancelled trial |
| D19.9 outbound redaction/attribution | R32 | `f19_reply_egress_redaction_test.go` |
| D19.10 DB admission/session attribution | R32 | `f19_db_admission_control_test.go` |
| F20-D9 regression gate | R31, AC12 | `f20_self_improvement_test.go` + `TestSelfImprovementConfigValid` |
| F20-D10 full-harness | AC12 | schema `aegis.improvement_result.v1` + config/store validation cho đủ 5 giá trị `harness_components` |

## 9. Điều kiện Go / No-Go

**Go** khi tất cả các mục sau đạt:
1. G0–G6 xanh; G7 xanh trên CI Linux hoặc có biên bản chấp nhận rủi ro từ lead (ghi rõ phần chưa chạy).
2. Không còn mục `[ ]` nào ở mức bắt buộc trong §4–§7 chưa có evidence (command + kết quả + thời điểm).
3. Mọi `Enforced by` của R23–R32 trỏ file test thực sự chứa ít nhất 1 test khẳng định đúng luật (không phải file rỗng/stub `t.Skip` vô điều kiện).
4. Không còn finding mức Cao/Chặn từ Security Reviewer chưa được xử lý hoặc chấp nhận bằng văn bản.
5. Sai lệch spec/implementation đã chốt (đặc biệt shape `x-aegis.evaluator` và tên file test R26/R32) được ghi vào spec hoặc handoff.

**No-Go / có điều kiện** nếu thiếu Postgres/NATS thật: chỉ được chốt phần "tĩnh/unit/fake đã xanh", liệt kê rõ các mục chưa kiểm chứng (apply migration, Asynq retry/redelivery thật, fan-out đa tiến trình, `DROP DATABASE` practice clone, `-race`).

## 10. Phụ lục A — Đối chiếu finding bảo mật mức Cao (Security Reviewer → QA)

> Nguồn: `docs/security/f18-security-review.md`, `f19-security-review.md`, `f20-security-review.md` (22/12). QA không đánh giá lại mức độ rủi ro; chỉ ánh xạ sang kiểm chứng bắt buộc trước Go.

| Finding | Nội dung kiểm chứng QA | Mục trong plan |
|---|---|---|
| F18-F1 | Practice clone không nhận credential DB thật; `DROP DATABASE` luôn chạy khi trial terminal (kể cả fail/cancel); tên DB tạm không chạm DB thật | §5.3 B8 |
| F18-F2 | Benchmark config override không được hạ chuẩn F17 (`isolation`, `egressBroker`, `readonly`, sovereign); validate/launch từ chối | §5.1, §5.3 |
| F18-F3 | Manual rescore kiểm `run_id ∈ factory_id` + workspace; cross-tenant trả 404/403, không đọc transcript tenant khác | §5.4 |
| F18-F4 | Transcript gửi judge ngoài đã scrub secret + tôn trọng chính sách sovereign/DLP; ghi rõ provider nội bộ nếu cần | §5.2 |
| F18-F5 | `scor:` budget nguyên tử: `SetLimit` first-writer-wins, không hở TOCTOU pre-check/post-charge, `ErrBudgetExceeded` chặn call sau | §5.2 |
| F19-F1 | Outbound reply chỉ tới repo/issue/thread thuộc workspace/factory (token tĩnh không bị confused deputy); test caller chèn `source_ref` lạ | §6.3 |
| F19-F2 | Route automation F13 cũ không lộ/sửa được hàng `factory_id` của workspace khác | §6.2, §6.3 |
| F19-F3 | `internal/redact` phủ token provider phổ biến (GitHub/Slack/Linear/AWS…); body reply không bị lưu thô trước khi gửi | §6.3 D19.9 |
| F19-F4 | Workspace ambiguity không làm mất delivery (hint `workspace_id`, candidate resolution, 409 không tạo work item) | §6.1, §6.2 |
| F19-F5 | Manual fire + legacy fire có vai trò/rate quota/idempotency; không nhân budget/work item vô hạn | §6.3 |
| F20-F1 | Improvement run dùng worker snapshot/security floor F17; không lộ API key thật mặc định; không tự push/merge ngoài quyền | §7.1, §7.2 |
| F20-F2 | Regression gate fail-closed: `unknown` không được coi là pass; candidate không sửa được golden suite/scorer; khóa `evalBudgetUSD` | §7.2 D9 |
| F20-F3 | Approval `console_proposal` không bị giả mạo qua generic `/approvals`; hook sau Update dùng CAS/state guard, race không đổi trạng thái sai | §7.2, §7.5 |
| F20-F4 | Cooldown/rate cap sau reject; mỗi proposal không mở `imp:` budget mới vô hạn | §7.1, §7.2 |
| F20-F5 | `pr_link`/`preview_url` attribution kiểm workspace/factory; URL allowlist; capability token run bị scope; blob local có quota/GC | §7.4 |
| F18-M1/M2, F19-M1..M4, F20-M1..M3 | Finding Trung bình: QA đối chiếu khi có tiêu chí rõ; các mục M3 (registry/rules) đã được Bug Fixer/lead xử lý một phần — giữ lại để kiểm tra tính đầy đủ khi tích hợp | Toàn bộ |

## 11. Biên bản chạy cổng QA — 18:19, 22/12 (trước khi lead nối wiring)

| Cổng / lệnh | Kết quả | Ghi chú |
|---|---|---|
| `go build ./internal/... ./cmd/gateway/... ./cmd/gatewayd/... ./cmd/aegis-cli/...` | **PASS** (exit 0) | Sau khi 3 lane F18/F19/F20 land; Bug Fixer `definition` cũng xanh |
| `go test -count=1 ./internal/factory/... ./internal/automation/... ./tests/integration/... ./tests/authz/...` | **PASS** | `artifact`, `blueprint`, `definition`, `eval`, `integration`, `metrics`, `selfimprove`, `worker`, `workitem`, `automation`, `tests/integration`, `tests/authz` đều `ok`; `integration/github` không có test file. Các test cần PG tự skip (`AEGIS_TEST_PG`/`AEGIS_PG_DSN` trống) |
| `go test -count=1 ./internal/router/...` | **FAIL 1 baseline** | Chỉ `TestAdminEndpointsExist/GET_/admin/` (404 do thiếu `admin-console/dist`); các test mới `factory_eval_routes_test.go`, `factory_integration_routes_test.go` xanh |
| `node --test tests/integration/{engine_matrix,env_allowlist,tool_policy}_test.mjs` | **PASS** (38 test, exit 0) | Không hồi quy node-daemon hiện có |
| `node tests/integration/load_bearing_rules_test.mjs` | **PASS** (2/2) | Sau khi 3 file test R23–R25 của F18 land; R26–R32 trỏ file thật, có `func Test…` |
| `node tests/qa/f18_f20_contract_gate.mjs` | **FAIL 14 / PASS 166 / WARN 4** | Xem danh sách dưới — chủ yếu là việc còn lại của lead/console/daemon và 1 lỗi migration thật |

### 11.1 Phát hiện QA cần xử lý

1. **[Cao — R7] `db/migrations/0021_self_improvement.sql` thiếu `BEGIN;` / `COMMIT;`.** Comment đầu file ghi "Up-only, 1 transaction (R7)" nhưng quét toàn file chỉ có 0 `BEGIN`, 0 `COMMIT`; `0019`/`0020` có đủ. Hậu quả: migration chạy auto-commit từng câu, lỗi giữa chừng để lại schema dở dang; vi phạm R7 và tiêu chí nghiệm thu. **Đề nghị lane F20/lead bọc `BEGIN;` … `COMMIT;` (không sửa migration cũ).**
2. **[Cao — phạm vi AC] Thiếu console UI F20:** không có `admin-console/src/screens/FactoryMetrics.tsx`, `FactoryImprovements.tsx`, test vitest tương ứng, route trong `App.tsx`. Handoff F20 tự ghi "Deferred (F20.1 / other lanes): Console UI". Đây là AC console minimal của F20 (§11) — lead cần phân công hoặc chấp nhận defer có văn bản.
3. **[Cao — D19.9/D19.10/B8] Thiếu node-daemon `executors/self_improve.mjs` và routing `Context.kind='self_improvement'`** trong `daemon.mjs`; chưa có bridge từ key nội bộ `aegis_practice_db_url`/`PracticeDBURL` (bench.go) sang env trial `AEGIS_PRACTICE_DB_URL` (spec F18 §5.1.4). Handoff F20 cũng ghi defer node daemon executor.
4. **[Chờ lead] Wiring production chưa có:** `RegisterEvalRoutes`, `RegisterFactoryIntegrationRoutes`, `RegisterFactoryWebhookRoutes`, `RegisterF20Routes`, `RegisterF20MCPTools`, guard/hook approval `factory.improvement`, worker Asynq `integration:deliver`/`integration:reply` mới chỉ là hàm/seam, chưa có call site trong `cmd/gateway`/`cmd/gatewayd` (đúng theo handoff các lane bàn giao cho lead). Trước khi nối, route/MCP chưa chạy thật trên gateway binary.
5. **[Chốt spec] Shape `x-aegis.evaluator`:** spec F18 §4.1/§9 ghi scalar `evaluator: deterministic` + `rules[]` ngang cấp; registry F15 (`xaegis.go`) và lane F18 dùng object `{mode: llm|deterministic, rules[]}` (đã có test positive/negative). Cần cập nhật spec/AC theo object để tránh drift.
6. **[Ghi nhận — F18-F3]** `POST /api/v1/scorers/{slug}/results` (manual result) hiện lấy `run_id`/`state`/`output_text` do caller gửi và không đọc transcript từ store; vì vậy không có đường đọc transcript tenant khác, nhưng cũng chưa bind `run_id` với `factory_id`/workspace. Security Reviewer/lead nên xác nhận cách đóng finding này (khi có transcript loader cần kiểm tra ownership trước).
7. **[Đã xử lý] Registry `x-aegis`:** Bug Fixer đã thêm khóa F17/F18/F20 (`isolation`, `egressBroker`, `evaluator` object, `practiceClone`, `metrics`, `selfImprovement`, `regressionGate`…); `go test ./internal/factory/definition/...` xanh. Policy rules cho `aegis_factory_metrics`/`aegis_improvement_list` đã có trong `deploy/aegis_permissions.yaml` (dòng 44–47).
8. **Chưa kiểm chứng được trên máy QA:** apply 0019→0020→0021 trên Postgres sạch; Asynq retry/redelivery + Redis lock thật; fan-out đa tiến trình; `DROP DATABASE` practice clone thật; console vitest (chưa có dep/UI); `-race` (cần CI Linux); judge provider thật. Các mục này phải chạy trên CI/staging trước Go cuối.
