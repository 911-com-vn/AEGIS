# AEGIS Software Factory — Bảng tiến độ tổng thể F15–F21

> **Cập nhật lần cuối:** 2026-12-25  
> **Chương trình:** AEGIS Platform Software Factory (theo mô hình Warp Factories + Microsoft Agent Platform + Zite)  
> **Direction:** [aegis-software-factory-direction.md](../../architecture/aegis-software-factory-direction.md)  
> **Contract anchor (normative):** [2026-12-21-aegis-software-factory-spec-index.md](./2026-12-21-aegis-software-factory-spec-index.md) — D1–D7, L1–L20, R16–R36

## 0. Trạng thái tổng quan

| Hạng mục | Trạng thái |
|---|---|
| Nghiên cứu & định hướng | ✅ Xong (2026-12-21) |
| Contract anchor + quyết định D1–D7 + lead review L1–L20 + rules R16–R36 | ✅ Xong (cập nhật 2026-12-23) |
| 7 spec thiết kế F15–F21 | ✅ Xong (F17/F19/F20 có **Spec Delta 2026-12-23.2**; thêm **F21**) |
| **Implementation** | ✅ **F15–F21 gồm toàn bộ Spec Delta Queue (`0022`) và F21 (`0023`)** |
| Plan implement (writing-plans) | F15–F21 đã implement theo `Spec-Rev 2026-12-23.2`; không sửa migration đã ship (R7) |
| Test/acceptance | `go test ./...` toàn xanh với Postgres thật (`aegis_test`, 20 migration `0005`–`0023` checksum khớp), R1–R36 2/2, QA gate 181 PASS/0 FAIL/0 WARN, admin-console `build:embed` + vitest 19/19 + `tsc --noEmit` xanh |

**Giai đoạn hiện tại: F15–F21 + Delta Queue xong → kiểm chứng hạ tầng thật (Redis/NATS/Docker/CI Linux) và rà soát bảo mật.**

## 1. Bảng tiến độ theo phase

| Phase | Tên | Spec | Spec-Rev | Impl-Rev | Impl | Test | Migration | Ước lượng | Phụ thuộc |
|---|---|---|---|---|---|---|---|---|---|
| **F15** | Factory Definition as Code | [F15](./2026-12-21-aegis-f15-factory-definition-design.md) | `2026-12-21` | `2026-12-22` | ✅ | ✅ | `0016_factories.sql` | ~8 người-ngày (13 task) | — |
| **F16** | Work Item + Blueprint runtime + Foreman + Gates | [F16](./2026-12-21-aegis-f16-work-item-blueprint-design.md) | `2026-12-26` | `2026-12-26` | ✅ `v1 + Δ1–Δ7` | ✅ | `0017`, `0028` | ~9.75 ngày (10 task) | F15 |
| **F17** | Workers + Skills + Model Router | [F17](./2026-12-21-aegis-f17-workers-skills-router-design.md) | `2026-12-25.1` | `2026-12-25.1` | ✅ `v1 + Δ1–Δ26` | ✅ | `0018, 0022, 0024–0027` | Hoàn tất toàn bộ **530/530** mục OpenBot + Orca + `F17-Δ3` ACP `onPermission` | F15, F16 |
| **F18** | Scorers + Benchmarks | [F18](./2026-12-21-aegis-f18-scorers-benchmarks-design.md) | `2026-12-25` | `2026-12-25` | ✅ | ✅ | `0019_scorers_benchmarks.sql` | ~12–13 ngày (9 task) | F16, F17 |
| **F19** | Integrations + Event automations + Factory endpoints/MCP | [F19](./2026-12-21-aegis-f19-integrations-automations-design.md) | `2026-12-26` | `2026-12-26` | ✅ `v1 + Δ1…Δ4` | ✅ | `0020` *(shipped)* + `0022` | v1 xong + ~2.5d Δ | F16 |
| **F20** | Self-improvement + Metrics + Artifacts | [F20](./2026-12-21-aegis-f20-self-improvement-metrics-design.md) | `2026-12-26` | `2026-12-26` | ✅ `v1 + Δ1–Δ4` | ✅ | `0021` *(shipped)* + `0022` | v1 xong + ~2d Δ | F18, F19 |
| **F21** | Workspace Business Systems, Workflow DX & Security Scan *(Zite-inspired)* | [F21](./2026-12-23-aegis-f21-workspace-apps-workflows-design.md) | `2026-12-23.2` | `2026-12-23.2` | ✅ | ✅ | `0023_workspace_apps_workflows.sql` | ~16–18 ngày (8 task) | F15–F20 + `0022` |

## 1.5. Spec Delta Queue (Post-v1 Addenda — Điểm vào cho AI Coding)

> **Quy tắc bắt buộc cho AI Coding Agent:** Khi `Spec-Rev > Impl-Rev`, phần v1 đã ship KHÔNG được coi là xong hoàn toàn. Kiểm tra bảng dưới để biết chính xác delta nào cần code thêm. **Tuân thủ R7:** tuyệt đối không sửa các migration đã ship `0016`–`0021`; gom toàn bộ DDL bổ sung của các delta F17/F19/F20 vào migration mới `db/migrations/0022_f17_f20_zite_deltas.sql`.

| Delta ID | Phase | Spec-Rev | Trạng thái | Migration (R7) | Nội dung cần implement | Tham chiếu Spec |
|---|---|---|---|---|---|---|
| **F17-Δ1** | F17 | `2026-12-23.1` | ✅ | `0022` (optional) | Egress Broker ghi trace nhẹ outbound call `{run_id, stage_run_id, target_host, method, status_code, duration_ms, blocked}` phục vụ timeline History | F17 §8.2.1 #5 |
| **F17-Δ2** | F17 | `2026-12-23.2` | ✅ | — (env/code) | **Semantic Model Tiers (`W16`)**: resolve `model: tier:<slug>` qua `AEGIS_MODEL_TIERS`, vẫn chặn `tier: cloud` trên workspace `sovereign` | F17 `W16`, §7 |
| **F17-Δ3** | F17 | `2026-12-25.1` | ✅ *(P0 + P1/P2 xong)* | — (node-daemon/gateway/console) | **OpenBot ACP Flavor & Resilience Harness (`W17`–`W19`)**: P0 xong (`acp_flavors.mjs`, `acp.mjs`, `checkACPAgent`, process-group cleanup). P1/P2 đã hoàn tất toàn bộ: cầu nối `onPermission` NATS request-reply fail-closed (`createNatsPermissionRequester` ↔ `SetPermissionRequestHandler` ↔ `ApprovalStore` ↔ `PublishPermissionReply` ↔ `Approvals.tsx`), `_session/steering` HTTP/UI (`/admin/runs/:id`), `TurnSlots`, `account_pool`, `mcp_discovery`, và `provider-runtime-blocklist.json` | F17 `W17`–`W19` |
| **F17-Δ4** | F17 | `2026-12-24.1` | ✅ *(`#1`–`#10` xong)* | — (node-daemon/queue/budget/router/console) | **OpenBot Adoption Backlog — Top 10 (§17)**: ✅ `#1` `provider_temp.mjs`, `#2` suspend re-check `POST /runs` + `DispatchHandler`, `#3` `diagnostics.mjs`, `#4` `runtime_blocklist.mjs` + `provider-cli-canary.yml`, `#5` `turn_slots.go`, `#6` `run_steer_routes.go` + NATS steer + `RunDetail` UI + `EventStream` question/diagnostic, `#7` `attention_routes.go` + `AppShell` badge, `#8` `account_pool.go`, `#9` `compaction.mjs`, `#10` `skill_compat.go` + `mcp_discovery.go` | F17 §17 |
| **F17-Δ5** | F17 | `2026-12-24.2` | ✅ *(`#1`–`#20` xong)* | — (node-daemon/cluster/queue/approval/automation/knowledge/budget/router/metrics/console) | **OpenBot Wave 2 Backlog — 20 hạng mục (§18)**: ✅ `#1` `handoff.mjs`, `#2` `mcp_registry.go`, `#3` `run_recovery.mjs` `retryUpdate` + `EventStream.tsx`, `#4` `drain_and_orphan.go` (+ `ApplyStandbyByLabel` + boot sweep), `#5` `work_steps.mjs`, `#6` `oauth_relay.go`, `#7` `followup_queue.go` + `card_state.go`, `#8` `subagent_tracker.mjs`, `#9` `watchdog.mjs`, `#10` `skill_library.go`, `#11` `routine_policy.go`, `#12` `memory_review.go`, `#13` `channel_trigger.go`, `#14` `pricing.go`, `#15` `worktree.mjs` `worktreeEnvPaths`, `#16` `credential_envelope.mjs`, `#17` `telemetry_policy.go`, `#18` `media_limits.go`, `#19` `image_redact.ts`, `#20` `cua_driver.mjs` | F17 §18 |
| **F17-Δ6** | F17 | `2026-12-24.3` | ✅ *(Wave 1 — 17 P0 xong)* | — (node-daemon/budget/queue/approval/automation/router) | **OpenBot + Orca 100-item Plan Wave 1 (§19)**: ✅ `#1` blocklist populated, `#2` ACP min floors, `#3` `agy 1.6.3 acp` preset, `#4` `agy_env_sanitizer.mjs`, `#11–#12` `quota_groups.go`, `#21` `busy_mode.go`, `#22` `automation_store.go`, `#23` `schedule_spread.go`, `#31` `ack_batch.mjs`, `#32` 2-tier watchdog + sleep, `#33–#34` `tunnel_drain.go`, `#41` MCP restriction guard, `#52` `tool_output_limits.go`, `#61` hardened quiet marker, `#81` `inferRepoToolRequirements` | F17 §19 |
| **F17-Δ7** | F17 | `2026-12-24.4` | ✅ *(Wave 2 — 22 P1 xong)* | — (node-daemon/router/redact/cluster/identity/automation/workitem/budget/queue/console) | **OpenBot + Orca 100-item Plan Wave 2 (§20)**: ✅ `#5,#6,#9,#10,#13,#15,#16,#20,#24,#25,#27,#28,#29,#35,#36,#38,#42,#44,#45,#47,#48,#50` | F17 §20 |
| **F17-Δ8** | F17 | `2026-12-24.5` | ✅ *(Wave 3 — 17 P1 xong)* | — (node-daemon/cluster/automation/worker/knowledge/workitem/console) | **OpenBot + Orca 100-item Plan Wave 3 (§21)**: ✅ `#51,#53,#57,#59,#62,#64,#68,#71,#72,#82,#83,#84,#86,#90,#91,#92,#95` | F17 §21 |
| **F17-Δ9** | F17 | `2026-12-24.6` | ✅ *(Wave 4 — 23 P2 xong)* | — (node-daemon/tests/budget/automation/config/router/approval) | **OpenBot + Orca 100-item Plan Wave 4 (§22)**: ✅ `#7,#8,#14,#17,#18,#19,#26,#30,#37,#39,#40,#43,#46,#49,#54,#56,#58,#63,#65,#66,#67,#69,#70` | F17 §22 |
| **F17-Δ10** | F17 | `2026-12-24.6` | ✅ *(Wave 5 — 15 P2 xong)* | — (worker/knowledge/cluster/router/automation/integration/approval/metrics/node-daemon/console) | **OpenBot + Orca 100-item Plan Wave 5 (§22)**: ✅ `#73,#74,#75,#76,#77,#78,#80,#85,#87,#88,#89,#94,#96,#99,#100` | F17 §22 |
| **F21+-W6** | F17/F21 | `2026-12-24.6` | ✅ *(Wave 6 — 6 P3 xong)* | — (router/console/node-daemon) | **OpenBot + Orca 100-item Plan Wave 6 (§22)**: ✅ `#55,#60,#79,#93,#97,#98` | F17 §22 |
| **F17-Δ11..Δ15** | F17/UI/Sys | `2026-12-24.11` | ✅ *(Waves A–E — `#101`–`#200` xong)* | `0025` *(applied)* | **UI & System 100-item Plan (§23)**: live `ErrorBoundary`, `StatusBar`, `ShortcutKeyCombo`, `HostRuntimeBadge`, `instance_lock`, `lifecycle_gate`, `machine_metrics`, `released_schemas_test`, `0025_ui_system_next_100.sql` | F17 §23 |
| **F17-Δ16..Δ20** | F17/UI/Sys | `2026-12-24.16` | ✅ *(Waves F–J — `#201`–`#300` xong)* | `0026` *(applied)* | **UI & System Next 100 Plan (§24)**: live `async_io_probe`, `bounded_log_writer`, Weak ETag `304`, `/system/support-bundle`, `/agents/:agentId/notifications`, `QuickOpen` composed+vim, `aria-live`, `useSidebarResize`, `NativeChatRecoveryBanner`, `RadialProgress`, `SetupGuidePanel`, `provider_fakes/conformance` | F17 §24 |
| **F17-Δ21..Δ26** | F17/Arch/UI | `2026-12-24.21` | ✅ *(Waves K–P — `#301`–`#500` xong)* | `0027` *(applied)* | **Arch & UI 200 Plan (§25)**: live `Retry-After`, `hook_events` truncate-safe tail, `/system/drain-status`, `document.title`, `narrow-window`, `ToastHost`, `DefaultServerRecovery`, `/` search + filters, `FollowUpsPanel` live, `activity-group-timeline`, `CopyActionButton`, `Sparkline`, `AgentUsagePanel`, `ServerVaultPanel`, `same_secret`, `ed25519_sig` | F17 §25 |
| **F17-Δ27** | F17/MCP/Skill | `2026-12-25.2` | ✅ *(Waves 1–5 xong)* | `0024` *(reused)* | **Unified MCP & Skill Inheritance**: `MCPAccessStore` Postgres hydration/persistence (`mcp_agent_grants`), `RenderEngineConfigForAgent` + `DispatchMCPServersForAgentHook`, Factory `worker.md > workerDefaults > factory.yaml > Gateway SSOT` MCP merge into `workitem/dispatch.go`, `node-daemon/mcp_adapter.mjs` (ACP `mcpServers[]` + Windows/POSIX command normalization + `npx` warning + Orca `#41` restriction guard), `node-daemon/codex_staging.mjs` (`config.toml` + `~/.agents/skills` + `~/.codex/skills`), `W0530_SKILL_ENGINE_MISMATCH` warning, `DetectLostSkills` on `factoryApply`, `LocalSkillLibrary` hydration, Admin Console `McpServersPanel` + `WorkersTab`/`RunDetail` badges | `mcp_skill_unification_plan.md` |
| **F17-Δ28** | F17 | `2026-12-26.1` | ✅ | — | Bước `implement` không được giao cho engine không có công cụ (`deepseek`) | [spec F17](./2026-12-21-aegis-f17-workers-skills-router-design.md) |
| **F17-Δ29** | F17 | `2026-12-26.2` | ✅ | — | Executor `deepseek` báo chi phí để trần ngân sách áp dụng được | [spec F17](./2026-12-21-aegis-f17-workers-skills-router-design.md) |
| **F19-Δ1** | F19 | `2026-12-23.1` | ✅ | `0022` | **Automation DX (`D19.11`)**: `/fire` hỗ trợ `mode="test"`, `use_last_delivery`, `sample_payload`, `skip_waits`, `resume_from_stage`; ghi `skip_reason`; `paused_connection`; cron timezone; trigger kind `db_change` | F19 `D19.11`, §5.2, §6.4 |
| **F19-Δ2** | F19 | `2026-12-23.2` | ✅ | `0022` | **Safe Import/Clone (`D19.12`)**: automation từ import/clone template mới mặc định `enabled=false` + `last_status='unpublished'` | F19 `D19.12` |
| **F20-Δ1** | F20 | `2026-12-23.2` | ✅ | `0022` | **Per-Member Rolling Spend Ceiling (`F20-D11`)** (`principal_spend_limits`, `GET/PUT /api/v1/workspaces/{id}/spend-limits`, `limit=0` khóa ngay) + **Hard-delete artifact purge** (`POST /api/v1/artifacts/{id}/purge`) | F20 `F20-D11`, §6.2, §7 |
| **F19-Δ3** | F19 | `2026-12-25` | ✅ | — | Sửa webhook bị 401; trả lời về GitHub/Linear/Slack; bỏ qua webhook do chính câu trả lời sinh ra | F19 `F19-Δ3` |
| **F20-Δ2** | F20 | `2026-12-25` | ✅ | — | Áp dụng hạn mức chi tiêu theo thành viên khi gửi run của factory | F20 `F20-Δ2` |
| **F21** | F21 | `2026-12-23.2` | ✅ | `0023` | Triển khai toàn bộ phase F21 (3-tier integrations, 4 agent modes, Dynamic DB + Formula/Lookup/Rollup/Auto-ID + AI Field `test-sample`, Named/Safety Backups, Safe Clone, Outbound Webhooks, Security Scan, Preview Proxy F20.1) | F21 §1–§9 |
| **F16-Δ7** | F16 | `2026-12-26` | ✅ | — | Cổng khai trên một nhóm bước được mở khi nhóm xong | F16 `F16-Δ7` |
| **F19-Δ4** | F19 | `2026-12-26` | ✅ | — | Trả lời gửi lại không còn bị trả lời sau vượt lên | F19 `F19-Δ4` |
| **F20-Δ4** | F20 | `2026-12-26` | ✅ | — | Đóng đề xuất không báo lại; `decision_blocked`; ngân sách task trừ chi phí giữa run | F20 `F20-Δ4` |
| **F5-Δ1** | F5 | `2026-12-26` | ✅ | — | Webhook quyết định phê duyệt cho hệ thống ngoài; thông báo khi factory mở cổng | [thiết kế](./2026-12-26-aegis-approval-webhook-design.md) |
| **F16-Δ8** | F16 | `2026-12-26` | ✅ | `0030` | Rẽ nhánh theo `outputs` (`x-aegis.if`); `maxEntries` cho từng bước | [spec F16](./2026-12-21-aegis-f16-work-item-blueprint-design.md) |
| **F16-Δ9** | F16 | `2026-12-26` | ✅ | — | Ba mẫu factory; chạy thử không gửi run (console chưa làm) | [spec F16](./2026-12-21-aegis-f16-work-item-blueprint-design.md) |
| **F16-Δ10** | F16 | `2026-12-26` | ✅ | `0033` | Các bước của một work item chạy trên cùng một node | [thiết kế](./2026-12-26-aegis-parallel-stages-design.md) |
| **Ops-Δ1** | F12/F19/F20/F21 | `2026-12-26` | ✅ | `0037, 0039–0042` | PR `#29`–`#42`: `roles/tags`, `interventions` API, transactional `ws_change_outbox`, `preview_ticket` HMAC + `ArtifactPreviewModal`, `run_parent` (0039), `node_cert_revocations` (0040), `run_state` ops columns (0041), `db_change` kind (0042), cascade cancel, REST `await`/`interrupt` | `main` (`#29`–`#42`) |
| **OF-W1** (`F16-Δ11..13`, `F17-Δ30`) | F16/F17/F18 | `2026-12-27.1` | ✅ | — | **Overnight Factory Đợt 1**: Trusted harness `verifyCommands` + `maxAddedLines` (`insertions`) + `forbiddenPaths`, `contextMode: blind_review`, nâng cấp templates (`night-shift-queue`, `weekly-gardening`, 3 Codex rules) | [spec tổng](./2026-12-27-aegis-overnight-factory-deltas-design.md) |
| **OF-W2** (`F15-Δ1`, `F16-Δ14`, `F17-Δ31`, `F19-Δ5`, `F20-Δ5`) | F15/F16/F17/F19/F20 | `2026-12-27.1` | ✅ | `0043` | **Overnight Factory Đợt 2**: Strict 4-field ticket contract + budget prompt injection; `factories.paused` kill switch + `shiftWindow` + Morning Digest từ Postgres ledger + Admin Console UI | [spec tổng](./2026-12-27-aegis-overnight-factory-deltas-design.md) |
| **OF-W3** (`F16-Δ15`, `F17-Δ32`) | F16/F17 | `2026-12-27.1` | ✅ | `0044` | **Overnight Factory Đợt 3**: `x-aegis.bestOf` (Best-of-3) với mechanical winner selector (`verify` → `diff_added` → `runtime_ms`), `branch_slot` + `promoteBranchSlot`, pre-warmed repo mirror cache + `validateEgressAllowlist` | [spec tổng](./2026-12-27-aegis-overnight-factory-deltas-design.md) |

## 2. Milestones

| Mốc | Điều kiện hoàn thành | Trạng thái | Ngày |
|---|---|---|---|
| **M0 — Design** | direction + anchor + 6 spec + lead review | ✅ Done | 2026-12-21 |
| **M1 — F15 Definition as Code** | `aegis factory validate` trên definition OFS mẫu; `0016` apply; apply human-only; snapshot immutable | ✅ (chưa test Postgres thật) | 2026-12-22 |
| **M2 — F16 Work Item + Blueprint runtime** | 1 work item chạy hết blueprint với gate qua approval broker; đủ audit + decision evidence | ✅ (chưa test Postgres/NATS thật) | 2026-12-22 |
| **M3 — F17 Workers** | worker.md → engine/model/skills/router → DispatchTask; worker snapshot bất biến | ✅ (chưa test Postgres/Docker/broker thật) | 2026-12-22 |
| **M4 — F18 Evaluation** | LLM judge scorers + benchmark suite trên task pin SHA | ✅ (test trọn vòng với judge giả; chưa checkout SHA, chưa thử judge thật) | 2026-12-22 |
| **M5 — F19 Integrations** | webhook → automation filter → work item; reply về nguồn; Factory MCP tool; endpoint `POST /factories/{id}/work-items` | ✅ (chưa test Postgres/webhook provider thật) | 2026-12-22 |
| **M6 — F20 Improvement** | self-improvement 2 mode + metrics dashboard + artifacts | ✅ (Postgres + SPA embed + vitest 19/19 xanh) | 2026-12-22 |
| **M7 — F17–F20 Deltas + F21** | `0022` Zite deltas + `0023` Workspace Business Systems, R33–R36 | ✅ (chưa test Redis/NATS/Docker thật) | 2026-12-23 |

## 3. Deliverables đã có

| Artifact | Đường dẫn | Ngày | Commit |
|---|---|---|---|
| Phân tích định hướng | docs/architecture/aegis-software-factory-direction.md | 2026-12-21 | 164e276 |
| Contract anchor (D1–D7, L1–L20, R16–R29) | docs/superpowers/specs/2026-12-21-aegis-software-factory-spec-index.md | 2026-12-21 | 1c9ea2d, d155aab |
| F15 spec | docs/superpowers/specs/2026-12-21-aegis-f15-factory-definition-design.md | 2026-12-21 | d155aab |
| F16 spec | docs/superpowers/specs/2026-12-21-aegis-f16-work-item-blueprint-design.md | 2026-12-21 | d155aab |
| F17 spec | docs/superpowers/specs/2026-12-21-aegis-f17-workers-skills-router-design.md | 2026-12-21 | d155aab |
| F18 spec | docs/superpowers/specs/2026-12-21-aegis-f18-scorers-benchmarks-design.md | 2026-12-21 | d155aab |
| F19 spec | docs/superpowers/specs/2026-12-21-aegis-f19-integrations-automations-design.md | 2026-12-21 | d155aab |
| F20 spec | docs/superpowers/specs/2026-12-21-aegis-f20-self-improvement-metrics-design.md | 2026-12-21 | d155aab |
| Bảng tiến độ này | docs/superpowers/specs/2026-12-22-aegis-software-factory-progress.md | 2026-12-22 | (commit này) |

## 4. Quyết định đã chốt (tóm tắt)

**User (2026-12-21) — D1–D7:** D1 tương thích Open Factory Spec v0.2.0 100%; D2 foreman là agent hội thoại; D3 definition lưu git + managed; D4 LLM judge khai báo được; D5 self-improvement tham số `definition_pr` | `console_proposal`; D6 runner label/setup/networkPolicy per factory; D7 giữ governance AEGIS (approval broker, budget, audit, capability, merge thuộc repo).

**Lead review (2026-12-21) — L1–L20** (đầy đủ: anchor §5.1). Đáng nhớ:

- **L2** `definition_snapshot_id` (`fdef_*`) là tên canonical toàn bộ 6 spec.
- **L4–L6** gate: `PrincipalID=system:foreman`, human được tự trả lời gate (decision-auth vẫn chặn agent); TTL 24h, expiry → reissue giữ `awaiting_gate`; `done` reopen được bằng follow-up.
- **L8** `imports/extends` defer **F15b** (OFS §4.1 optional capability, lỗi `E0410_IMPORT_UNRESOLVED`).
- **L19** improvement run không phải work item; `console_proposal` qua approval broker `factory.improvement`; F20 sở hữu `artifacts`.
- **L17** capability scope names (`factory.read`, `work_item.*`) **chưa enforce** v1 → follow-up.

## 5. Follow-up / nợ kỹ thuật (ngoài estimate, defer có chủ đích)

| # | Việc | Xuất phát | Kế hoạch |
|---|---|---|---|
| 1 | **F15b**: `imports/extends` resolution (git-hosted shared components; `warp/*` không có ngoài Warp) | L8 / F15 | sau F15 |
| 2 | Enforce capability scope names (`factory.read`, `work_item.*`) + permissions config | L17 / F19 | sau F16 |
| 3 | Router LLM classifier (`type: prompt/complexity`) | L11 / F17 | F18+ |
| 4 | Grounding injection vào prompt F17 | L12 / F17 | sau F17 |
| 5 | Preview URL serving (v1 chỉ record) | F20 | ✅ Xong (`#29` + `#34`: `preview_ticket.go` + `ArtifactPreviewModal`) |
| 6 | Retention / GC definition snapshot | F15 | sau F15 |
| 7 | GitHub App thay token tĩnh | F19 | sau F19 |
| 8 | GitLab / Azure DevOps / Teams / Jira adapters | F19 | sau v1 |
| 9 | Artifact blob shared storage/S3 cho HA | F20 | trước prod |

## 6. Rủi ro chính (từ 6 spec)

| Rủi ro | Ảnh hưởng | Giảm thiểu |
|---|---|---|
| Nested scope (stage groups) phức tạp | F16 runtime sai | goldens trước, feature flag nếu trượt |
| LLM judge bias / chi phí | F18 chất lượng + ngân sách | rubric cố định, sample rate, budget `scor:` cứng, transcript cap |
| Prompt injection vào judge | score sai | delimiter + system instruction, output chỉ nhận label |
| Self-improvement đề xuất sai | definition hỏng | không auto-apply; approval broker + PR review; audit |
| Snapshot/definition drift | work item bị reroute | pin `definition_snapshot_id`; không đọc active definition |
| Webhook spoof | tạo work item giả | verify HMAC fail-closed; delivery idempotency |

## 7. Việc tiếp theo (next actions)

1. ✅ Đã implement Spec Delta Queue §1.5 (`0022_f17_f20_zite_deltas.sql`) và F21 (`0023_workspace_apps_workflows.sql`), cập nhật `Impl-Rev` + R33–R36.
2. Kế tiếp: kiểm chứng hạ tầng thật (Redis/NATS/Asynq/Docker/runsc/Kata/judge provider), `-race` trên CI Linux, rà soát 15 finding bảo mật Cao F18–F20 trên code chốt.
3. ✅ Đã chốt F21 §10 (2026-12-23): giữ `ws_records` JSONB + GIN, CSV-only v1, preview bắt bearer (`private|team`, không `public`).

## 8. Lịch sử cập nhật

| Ngày | Nội dung |
|---|---|
| 2026-12-21 | Direction analysis (`164e276`) |
| 2026-12-21 | Contract anchor D1–D7 (`1c9ea2d`) |
| 2026-12-21 | 6 spec F15–F20 + lead review L1–L20 + R16–R29 (`d155aab`) |
| 2026-12-22 | Tạo file tiến độ tổng thể này |
| 2026-12-22 | Bổ sung kiến trúc học từ Microsoft AI Agent Platform (`microsoft_ai_agent_platform_vi.html`) vào spec F17–F20 và contract anchor (R30–R32): Tiered Isolation + Warm Pool + Egress Credential Broker + Hybrid Local/Cloud Router (F17); Deterministic Rubric + Trace→Golden Promotion + Practice DB Clone + Candidate Diff Mode (F18); Outbound DLP/Attribution + DB Admission Control + Legacy Intake (F19); Regression-Gated Candidate Eval F20→F18 + Full-Harness Optimization (F20) |
| 2026-12-23 | Tạo spec mới **F21** (`0022_workspace_apps_workflows.sql`, giữ nguyên F20 `0021`) học hỏi từ Zite (`zite.com/help/home`): 3-tier integrations, 4 agent modes, Dynamic DB + AI fields + `ws_change_outbox`, Outbound Webhooks (n8n/Make/Zapier), Security Scan, Preview proxy (F20.1); cập nhật Automation DX vào F19 (`test run`, `skip_reason`, `paused_connection`, `resume_from_stage`, `db_change`) và broker call trace vào F17; đồng bộ contract anchor (R33–R35) |
| 2026-12-22 | Cập nhật tiến độ implementation: F15 ✅, F16 ✅, F17 ✅ (theo bản spec cập nhật W13–W15; bàn giao `docs/runbooks/F17-implementation-handoff.md`) |
| 2026-12-22 | Hoàn tất F18 ✅, F19 ✅, F20 ✅ v1 (migrations `0019`–`0021`, R23–R32, wiring gateway/gatewayd, console + daemon executor); bàn giao `docs/runbooks/F18-F20-integration-handoff.md` |
| 2026-12-23 | Kiểm chứng Postgres thật: DB `aegis` có 18 migration checksum khớp; tạo `aegis_test` chạy `go test ./...` toàn xanh; sửa 3 lỗi baseline + lỗi cô lập schema test F19 |
| 2026-12-23 | Rà soát đợt 2 Zite (toàn bộ 199 trang `/llms.txt`): bổ sung Semantic Model Tiers `W16` (F17), Safe Import/Clone `Unpublished` `D19.12` (F19), Per-Member Rolling Spend Ceiling `F20-D11` + Artifact `/purge` (F20), Formula/Lookup/Rollup/Auto-ID + AI Field `test-sample` + Named/Safety DB Backups + Safe Clone (F21); tách migration `0022_f17_f20_zite_deltas.sql` (tuân thủ R7) + `0023_workspace_apps_workflows.sql`; bổ sung **Spec Delta Queue §1.5** + `Spec-Rev`/`Impl-Rev` + giao thức AI Coding trong `AGENTS.md`/`CLAUDE.md` |
| 2026-12-23 | Hoàn tất triển khai `F17-Δ1/Δ2`, `F19-Δ1/Δ2`, `F20-Δ1` (`0022`) và F21 (`0023`); apply 20 migration lên `aegis` + `aegis_test`; `go test ./...` toàn xanh với Postgres thật, R1–R36 2/2, QA gate 179 PASS/0 FAIL; bàn giao `docs/runbooks/F21-deltas-and-workspace-handoff.md` |
| 2026-12-23 | Dọn tồn đọng: build SPA thật vào `internal/console/dist` (`build:embed`), vitest 19/19 + `tsc --noEmit`; lọc `is_test` test-run F19-Δ1 khỏi F20 metrics production (`postgres_source.go` + test Postgres thật); đồng bộ spec F18 §4.1 `x-aegis.evaluator = {mode, rules[]}`; bổ sung 3 test-plan artifact `f18_routes_test.go`, `f18_migration_test.go`, `f19_webhook_github_intake_test.go` → QA gate 181 PASS/0 FAIL/0 WARN |
| 2026-12-23 | Áp dụng kiến trúc ACP từ `openbot-hub/openbot` (`F17-Δ3`, `W17`–`W19`): cập nhật F17 spec (`Spec-Rev 2026-12-23.3`) + Spec Delta Queue §1.5; implement P0 trong `node-daemon/executors/acp_flavors.mjs` và nâng cấp `node-daemon/executors/acp.mjs` (JSON-RPC correlation, NDJSON line cap, `session/load`, `opencode`/`antigravity` flavors, presets, stall/loop/fake-success guards, `requestPermission`, `_session/steering`, `checkACPAgent`, process-group cleanup) |
| 2026-12-24 | Cập nhật `F17-Δ4` (§17, Top 10 OpenBot backlog, `Spec-Rev 2026-12-24.1`) và triển khai hoàn tất P0 `#1` (`provider_temp.mjs` + disk guard + startup sweep), `#2` (re-check principal `suspended` ở `POST /api/v1/runs` và `DispatchHandler.ProcessTask` với `asynq.SkipRetry`), `#3` (`diagnostics.mjs` phân loại `quota`/`rate_limit`/`auth`/`mcp_*`/`telemetry_noise`/`disk_space`) |
| 2026-12-24 | Hoàn tất toàn bộ `F17-Δ4 #4–#10`: `#4` (`runtime_blocklist.mjs`, `provider-runtime-blocklist.json`, `.github/workflows/provider-cli-canary.yml`), `#5` (`internal/queue/turn_slots.go`), `#6` (`run_steer_routes.go`, NATS steer listener trong `daemon.mjs`, `RunDetail.tsx` Steer form, `EventStream.tsx` question/diagnostic), `#7` (`attention_routes.go`, `AppShell.tsx` badge), `#8` (`internal/budget/account_pool.go`), `#9` (`node-daemon/compaction.mjs`), `#10` (`internal/factory/worker/skill_compat.go`, `internal/router/mcp_discovery.go`) |
| 2026-12-24 | Bổ sung & hoàn tất toàn bộ `F17-Δ5 #1–#20` (§18 OpenBot Wave 2 Backlog, `Spec-Rev` & `Impl-Rev` `2026-12-24.2`): wire `RegisterMCPRegistryRoutes`, `RegisterOAuthRelayRoutes`, boot `SweepOrphanedRuns`, `ApplyStandbyByLabel` trong `cmd/gatewayd/main.go`, `retryUpdate` trong `EventStream.tsx`; Node 32/32, Go 9/9 package, Vitest 27/27 + `build:embed` (`index-BecWw35Z.js`) + `gatewayd-new.exe` `BUILD_OK` |
| 2026-12-25 | Rà soát & đối soát đủ **530/530** mục OpenBot + Orca (`Batch 0a` 10 + `Batch 0b` 20 + `Batch 1–4` 500: `303 LIVE_WIRED`, `0 SCHEMA_READY`, `227 OPT_IN/LIB_READY`); hoàn tất `F17-Δ3` P1/P2 (`onPermission` NATS request-reply fail-closed giữa `acp.mjs` ↔ `nats_consumer.go` ↔ `handleACPPermissionRequest` (`RiskRead` → `write.local`) ↔ `ApprovalStore` ↔ `Approvals.tsx`); nối hàng loạt route/PG `0024`–`0027` (`presence`, `retention/policies`, `skills/library`, `branch-claims`, `runs/search`, `system/drain`, `oauth_relay_sessions`, `TurnSlots`, `CronTick` spread, `SchemaVersionStatus`, `SkillDraftHook`, `LoadPersonaBlock`, `FormatOutboundCard`, `ValidateWorkflowGraph`); sửa 2 lỗi UI (`Runs.tsx` `/` capture-phase không chèn `/`, `RunDetail.tsx` `AgentCommandFailure` cho cả `FAILED` và `ERROR`); đồng bộ `docs/upstream-reports/openbot-orca-wiring-audit.md` và spec headers `F17`–`F20` |
| 2026-12-26 | Đồng bộ PR `#29`–`#42` (`0036`–`0042`), hoàn tất F20.1 Preview Ticket + `ArtifactPreviewModal`, `run_state` ops columns (`0041`), `node_cert_revocations` (`0040`), `run_parent` (`0039`), `db_change` (`0042`), REST `POST /runs/:id/await` & `/interrupt` |
| 2026-12-27 | Tạo spec tổng Overnight Software Factory (`2026-12-27-aegis-overnight-factory-deltas-design.md`, 7 hạng mục / 3 đợt) và hoàn tất **Đợt 1 (`OF-W1`: `F16-Δ11..13`, `F17-Δ30`)** trên nhánh `local/overnight-factory-wave1`: trusted harness `verifyCommands` + `maxAddedLines` (`insertions`) + `forbiddenPaths` chống agent spoof, `contextMode: blind_review` cô lập ngữ cảnh + session mới, F18 deterministic rules (`diff_max_added`, `forbidden_paths_clean`), nâng cấp 3 template & thêm `night-shift-queue` + `weekly-gardening` |
| 2026-12-27 | Hoàn tất **Đợt 2 (`OF-W2`: `F15-Δ1`, `F16-Δ14`, `F17-Δ31`, `F19-Δ5`, `F20-Δ5`)** trên nhánh `local/overnight-factory-wave2`: migration `0043_factory_ops_controls.sql` (`factories.paused`), strict 4-field ticket contract (`reject`/`park_human`), tự động bơm `Execution Budget & Boundaries` vào `worker/prompt.go`, `ShiftWindowConfig` qua nửa đêm (`22:30–06:30`), chốt chặn pause trong `svcRunStage` + `CronTick`, `POST /factories/:id/pause|resume`, `GET /factories/:id/digest` (≤25 dòng thuần Postgres), và nút Kill Switch + panel Morning Digest trên Admin Console |
| 2026-12-27 | Hoàn tất **Đợt 3 (`OF-W3`: `F16-Δ15`, `F17-Δ32`)** trên nhánh `local/overnight-factory-wave3` (đủ 7/7 hạng mục Overnight Factory): migration `0044_stage_runs_branch.sql`, `x-aegis.bestOf` (1..3) + `bestOfWhenComplexity` + mechanical winner selector (`verify.passed` → `diff_added` → `runtime_ms`), `workitem_workspace.mjs` (`branch_slot` + `promoteBranchSlot`), `repo_cache.mjs` (local bare mirror + RO deps cache), và `validateEgressAllowlist` trong `container.mjs` |

## 9. Cách cập nhật file này

- Đổi `⬜` → `🔄` khi bắt đầu phase, `🔄` → `✅` khi acceptance criteria của spec được tick đủ.
- Điền cột Plan (link tới plan file khi có), cập nhật dòng Milestones + ngày.
- Thêm dòng vào §8 mỗi lần cập nhật.

