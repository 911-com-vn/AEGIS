# OpenBot + Orca Wiring Audit (`F17-Δ4` .. `F17-Δ15` + `Wave 6` + `Waves A–E`)

> **Ngày kiểm toán:** 2026-12-24  
> **Migrations mới đã apply lên Postgres `aegis`:**
> - `db/migrations/0024_orca_openbot_100.sql` (11 bảng, tuân thủ R7 — không sửa `0005`–`0023`).
> - `db/migrations/0025_ui_system_next_100.sql` (3 bảng: `relay_fences`, `retention_policies`, `node_machine_metrics`, tuân thủ R7 — không sửa `0005`–`0024`).
> - `db/migrations/0026_ops_runtime_201_300.sql` (2 bảng: `agent_notification_levels`, `diagnostic_bundle_records`, tuân thủ R7 — không sửa `0005`–`0025`).
> - `db/migrations/0027_arch_ui_301_500.sql` (3 bảng: `auth_event_journal`, `messaging_idempotency_keys`, `operator_presence_sessions`, tuân thủ R7 — không sửa `0005`–`0026`).

Phân loại trung thực theo 3 mức:
- **`LIVE_WIRED`:** đã nối trực tiếp vào `gatewayd`, `daemon.mjs`, hoặc `admin-console` và kiểm chứng live.
- **`SCHEMA_READY`:** đã có bảng Postgres trong `0024_orca_openbot_100.sql` + API/struct Go (còn tùy chọn chuyển adapter in-mem/file sang SQL repository).
- **`LIB_READY` / `OPT_IN`:** module thuần + unit test xanh, chỉ bật theo nền tảng/label/tính năng nâng cao (tránh over-engineering đường chạy chính).

## 1. Go / Gateway / Postgres (`LIVE_WIRED` & `SCHEMA_READY`)

| Hạng mục | Trạng thái | Chi tiết |
|---|---|---|
| `Δ4 #2` Principal suspend guard | `LIVE_WIRED` | `POST /api/v1/runs` (`403`) + `DispatchHandler` (`asynq.SkipRetry`) |
| `Δ4 #6` Mid-turn steer | `LIVE_WIRED` | `POST /api/v1/runs/:id/steer` + NATS + `RunDetail.tsx` |
| `Δ4 #7` Unified Attention Queue | `LIVE_WIRED` | `GET /api/v1/attention` + `AttentionBadge` |
| `Δ4 #10` MCP tool discovery | `LIVE_WIRED` | Route mounted (truyền `nil` cho `*MCPRegistry` động khi chưa cấu hình) |
| `Δ5 #2` SSOT MCP registry & `Δ6 #41` guard | `LIVE_WIRED` / `SCHEMA_READY` | `/api/v1/mcp/servers` + bảng `mcp_servers` (`0024`) |
| `Δ5 #4` Boot orphan sweep & label standby | `LIVE_WIRED` | `SweepOrphanedRuns` + `ApplyStandbyByLabel` |
| `Δ5 #6` OAuth callback relay | `LIVE_WIRED` / `SCHEMA_READY` | `/api/v1/oauth/relay` + `/oauth/relay/callback` + bảng `oauth_relay_sessions` (`0024`) |
| `Δ5 #7` FIFO follow-up queue & `Δ6 #21` BusyMode | `LIVE_WIRED` / `SCHEMA_READY` | `/api/v1/runs/:id/followups*` (`data/followup_queue.json`) + bảng `run_followup_queue` (`0024`) |
| `Δ5 #7` Persistent approval cards | `LIVE_WIRED` / `SCHEMA_READY` | `/api/v1/approvals/cards` + bảng `approval_cards` (`0024`) |
| `Δ5 #14` Pricing catalog | `LIVE_WIRED` | `GET /api/v1/models/pricing` |
| `Δ5 #17` `DO_NOT_TRACK` telemetry policy | `LIVE_WIRED` | Log boot + `GET /api/v1/system/capabilities` |
| `Δ5 #18` Raw media attachment limits | `LIVE_WIRED` | `POST /api/v1/attachments/validate` |
| `Δ6 #22` Approval automation policy | `LIVE_WIRED` / `SCHEMA_READY` | `/api/v1/approvals/automation/:agentId` (`data/approval_automation_policy.json`) + bảng `0024` |
| `Δ6 #33–#34` Wave drain plan | `LIVE_WIRED` | Log drain plan lúc shutdown + exposed trong `/system/capabilities` |
| `Δ7 #38` Non-secret state snapshot | `LIVE_WIRED` / `SCHEMA_READY` | Load boot / ghi shutdown `data/state_snapshot.json` + bảng `0024` |
| `Δ7 #44` CSP middleware | `LIVE_WIRED` | Mounted trước `console.Mount(app, "/admin")`, đã verify header thật |
| `Δ7 #47` Per-agent MCP access | `LIVE_WIRED` / `SCHEMA_READY` | `/api/v1/mcp/access/:agentId/:server` + bảng `mcp_agent_grants` (`0024`) |
| `Δ8 #62` Webhook call history | `LIVE_WIRED` / `SCHEMA_READY` | `GET /api/v1/webhooks/history` + bảng `webhook_call_history` (`0024`) |
| `Δ9 #46` Release asset policy | `LIVE_WIRED` | `GET /api/v1/releases/check` |
| `Δ9 #56` Plugin consent | `LIVE_WIRED` | `/api/v1/plugins/consent/:id/:version` |
| `Δ9 #70` Routine calendar preview | `LIVE_WIRED` | `GET /api/v1/automations/calendar-preview` (kèm FNV-1a spread) |
| Các helper chuyên biệt (`TurnSlots`, `account_pool`, `quota_groups`, `skill_library`, `skill_learner`, `persona_files`, `memory_review`, `fact_line_parser`, `session_search`, `branch_claims`, `orchestration_workers`, `channel_trigger`, `routine_policy`, `media_credit_gate`, `reset_credits`, `once_wait`, `workflow_wait`, `vault_broker`, `dashboard_auth`, `perf_notice`, …) | `LIB_READY` / `SCHEMA_READY` | Đã có unit test đầy đủ (và bảng `0024` cho skill library / branch claims) để nối vào các flow F18–F21 khi bật |

## 2. Node Daemon (`daemon.mjs`)

- **`LIVE_WIRED`:** `provider_temp.mjs`, `diagnostics.mjs`, `agy_env_sanitizer.mjs`, `agy 1.6.3 acp` preset, `watchdog.mjs` (`heartbeat-<nodeId>.json`), `crash_breadcrumbs.mjs`, `event_loop_probe.mjs`, `folder_workspace.mjs`, `runtime_blocklist.mjs` (blocklist + ACP min floors), `relay_markers.mjs` (`transport: 'ws'`).
- **`LIB_READY` / `OPT_IN`:** `ack_batch`, `account_drift`, `agy_retry_observer`, `archive_hook_env`, `compaction`, `compaction_prefs`, `connect_retry`, `credential_envelope`, `cua_driver` (`cap:computer-use`), `disk_analysis`, `dpapi_helper`, `emulator_sidecar` (`cap:emulator`), `github_device_flow`, `handoff`, `hook_spool`, `host_malloc_tunables` (Linux), `idle_restart`, `legacy_wsl_auth_drain`, `linux_secret_service` (Linux), `managed_cli_registry`, `osc7501_precedence`, `owned_runtime_cleanup`, `stall_stack`, `stream_backpressure`, `subagent_tracker`, `swarm_kill`, `tool_field_normalizer`, `version_compare`, `windows_path_merge`, `worktree_trust`, `work_steps`, `wsl_browser_relay`.

## 3. Admin Console (`admin-console/src/`)

- **`LIVE_WIRED`:** `AttentionBadge`, `Steer` form (`RunDetail.tsx`), `EventStream.tsx` (`question`, `diagnostic`, `retryUpdate`), `Runs.tsx` (auto model dropdown + profile guard), **`QuickOpenPalette` (`Ctrl+K` dùng `quick_open.ts`)**.
- **`LIB_READY` / `OPT_IN`:** `design_mode.ts`, `dictation_cleanup.ts`, `diff_annotations.ts`, `image_redact.ts`, `security_warning.ts`, `visual_card.ts` (unit test xanh, sẵn sàng nối vào modal/editor tương ứng).

## 4. Next 100 UI & System (`#101`–`#200`, Waves A–E: `F17-Δ11` .. `F17-Δ15`)

| Wave / Hạng mục | Trạng thái | Chi tiết |
|---|---|---|
| Wave A (`F17-Δ11`): `index.css` tokens, control scale, elevation, reduced-motion, spring press, `check:ui` | `LIVE_WIRED` | `npm run check:ui` pass (`0` hex literal violations in TSX/TS); bundled trong `index-DAweCbsK.css` |
| Wave A (`F17-Δ11`): `ErrorBoundary` + sticky `StatusBar` + `ShortcutKeyCombo` (`Quick open…`, `role="dialog"`) + shell-frame chrome | `LIVE_WIRED` | Nối trực tiếp trong `App.tsx` và `AppShell.tsx` (`h-screen`, cuộn độc lập để `StatusBar` luôn ghim ở đáy viewport) |
| Wave A (`F17-Δ11`): `SecuritySurface` + `ErrorReference` | `LIVE_WIRED` | `SecuritySurface` bọc `/admin/approvals` & policy `/admin/system`; `ErrorReference` (copy 1 click) nối trong `QueryErrorBanner.tsx` & `/admin/system` |
| Wave A (`F17-Δ11`): `UiBlockCard`, `ui_feedback.ts`, `store/chunked.ts`, `status_transaction.ts` | `LIB_READY` | Component/helper có unit test xanh (`wave_a_b_ui.test.tsx`), sẵn sàng nối vào từng screen chuyên biệt |
| Wave B (`F17-Δ12`): `HostRuntimeBadge` + cột `Models` | `LIVE_WIRED` | Nối vào cột `Runtime` & `Models` trong `admin-console/src/screens/Nodes.tsx` |
| Wave B (`F17-Δ12`): `SettingsGroup`/`SettingsRow` + `DynamicIsland` | `LIVE_WIRED` | `/admin/system` (nối `/api/v1/system/capabilities` & `/api/v1/models/pricing`) và `DynamicIsland` theo dõi `activeRuns` live trong `AppShell.tsx` |
| Wave B (`F17-Δ12`): `ReferenceChip`, `AgentCommandFailure`, `ui_ux_wave_b.ts`, `docs/UI_PRIMITIVES.md` | `LIB_READY` | Component/helper + docs đầy đủ, unit test xanh (`wave_a_b_ui.test.tsx`) |
| Wave C (`F17-Δ13`): `0025_ui_system_next_100.sql` (`relay_fences`, `retention_policies`, `node_machine_metrics`) + `released_schemas_test.go` | `SCHEMA_READY` / `LIVE_WIRED` | Đã apply lên Postgres `aegis` (`MIGRATE_0025_EXIT=0`); R7 guard test kiểm tra `0016`–`0025` |
| Wave C (`F17-Δ13`): `instance_lock.mjs`, `lifecycle_gate.mjs`, `machine_metrics.mjs` | `LIVE_WIRED` | Nối trực tiếp vào `node-daemon/daemon.mjs` |
| Wave C (`F17-Δ13`): `fence_broker.go`, `retention.go`, `card_scrub.go`, `channel_scope.go`, `coalesced_passes.mjs`, `atomic_json.mjs`, `captcha_guard.mjs`, `origin_guard.mjs`, `cli_update_check.mjs`, `workspace_sandbox_guard.mjs`, `agy_turn_usage.mjs` | `LIB_READY` / `SCHEMA_READY` | Đã có unit test Go/Node xanh (`f17_d13_15_node_test.mjs`, `internal/cluster`, `internal/redact`, `internal/automation`); chưa gắn hết vào HTTP routes/cron live |
| Wave D (`F17-Δ14`): `relay_ha_wave_d.go`, `storage_wave_d.go`, `system_guards_wave_d.mjs`, `provider_internals_wave_d.go`, `truth-object-restore.md` | `LIB_READY` | Unit test Go/Node xanh (`f17_d13_15_node_test.mjs`, `f17_d14_15_worker_test.go`, `f17_d13_15_cluster_test.go`) + runbook |
| Wave E (`F17-Δ15`): `wave_e_system.go`, `system_wave_e.mjs`, `template_validator.go`, `local-sqlite-tuning.md` | `LIB_READY` | Unit test Go/Node xanh + runbook |

## 5. Next 100 UI & System (`#201`–`#300`, Waves F–J: `F17-Δ16` .. `F17-Δ20`)

| Wave / Hạng mục | Trạng thái | Chi tiết |
|---|---|---|
| Wave F (`F17-Δ16`): composed `quick_open.ts`, `useStatusAnnouncement`, `useSidebarResize`, `queryClient` pause polling, `DelayedLoadingStatus`, `MenuItemBlockedReason`, `recent_input`, `NativeChatRecoveryBanner`, `ChartSize`, `SetupGuidePanel` | `LIVE_WIRED` | Nối trực tiếp trong `AppShell.tsx`, `Runs.tsx`, `RunDetail.tsx`, `FactoryMetrics.tsx`, `System.tsx`, `queryClient.ts` |
| Wave F (`F17-Δ16`): `ConfirmDialog`, `wave_f_primitives.ts` | `LIB_READY` | Component/helper có unit test xanh (`wave_f_g_ui.test.tsx`) |
| Wave G (`F17-Δ17`): `RadialProgress`, `chart_format.ts`, vim `j`/`k` trong `QuickOpen`, `dir="auto"` trong `EventStream` | `LIVE_WIRED` | Nối trực tiếp trong `Nodes.tsx`, `System.tsx`, `AppShell.tsx`, `EventStream.tsx` |
| Wave G (`F17-Δ17`): `WaveGCharts.tsx`, `wave_g_ui.ts`, `i18n/messages.ts` | `LIB_READY` | Chart/i18n/UX helpers có unit test xanh (`wave_f_g_ui.test.tsx`) |
| Wave H (`F17-Δ18`): `async_io_probe.mjs`, `bounded_log_writer.mjs`, `acp.mjs` (`EPIPE` + `skipOversized`), `etag_middleware.go` (`304`), `support_bundle.go` (`/api/v1/system/support-bundle` + nút tải `/admin/system`) | `LIVE_WIRED` | Nối trực tiếp trong `daemon.mjs`, `acp.mjs`, `system_wiring_routes.go`, `System.tsx` |
| Wave H (`F17-Δ18`): `concurrency_wave_h.mjs`, `priority_semaphore.go`, `db_scrub_compact.go`, `provider_fakes/conformance.mjs`, `release-upgrade-safety.md`, `test-antipatterns-and-perf-contracts.md` | `LIB_READY` | Unit test Go/Node + conformance harness 0-token + runbooks |
| Wave I (`F17-Δ19`): `0026_ops_runtime_201_300.sql` + `released_schemas_test.go` + `/api/v1/agents/:agentId/notifications` | `SCHEMA_READY` / `LIVE_WIRED` | Đã apply lên Postgres `aegis` (`MIGRATE_0026_EXIT=0`); route mounted trong `system_wiring_routes.go` (in-memory store chờ adapter SQL) |
| Wave I–J (`F17-Δ19/Δ20`): `concurrency_wave_i.mjs`, `system_wave_j.mjs`, `relay_trace_wave_i.go`, `db_replay_wave_i.go`, `workflow_dag.go`, `settings_reconcile.go`, `wave_j_system.go`, `telemetry-cutover-gates.sql` | `LIB_READY` | Unit test Go/Node xanh + SQL reference |

## 6. Next 200 Arch & UI (`#301`–`#500`, Waves K–P: `F17-Δ21` .. `F17-Δ26`)

| Wave / Hạng mục | Trạng thái | Chi tiết |
|---|---|---|
| Wave K (`F17-Δ21`): `client.ts` (`Retry-After` + single-flight), `hook_events.mjs` (truncate-safe tail), `/api/v1/system/drain-status` | `LIVE_WIRED` | Hoạt động trực tiếp trong `admin-console`, `node-daemon`, `gatewayd` |
| Wave K (`F17-Δ21`): `same_secret.go`, `ed25519_sig.go`, `auth_event_journal.go`, `arch_p0_wave_k.go`, `arch_p0_wave_k.mjs` | `LIB_READY` | Unit test Go/Node xanh |
| Wave L (`F17-Δ22`): `document.title`, `narrow-window`, `ToastHost`, `DefaultServerRecovery`, `QuickOpen` modal `j`/`k`, `/` search + status filters, `FollowUpsPanel` live (`/runs/:id/followups`), `TasksPanel`, `activity-group-timeline`, `CopyActionButton`, `Sparkline`, `AgentUsagePanel`, `ServerVaultPanel` | `LIVE_WIRED` | Nối trực tiếp trong `AppShell.tsx`, `Runs.tsx`, `RunDetail.tsx`, `EventStream.tsx`, `Nodes.tsx`, `System.tsx` |
| Wave L (`F17-Δ22`): `RailPage.tsx` | `LIB_READY` | Component dùng chung sẵn sàng áp cho các list screen tiếp theo |
| Wave M–N (`F17-Δ23/Δ24`): `arch_p1_wave_m.*`, `arch_p2_wave_n.*`, `messaging_wave_m.go`, `sync_wave_m.ts`, `wave_n_helpers.ts` | `LIB_READY` | Unit test Go/Node/Vitest xanh |
| Wave O–P (`F17-Δ25/Δ26`): `0027_arch_ui_301_500.sql` + `released_schemas_test.go` | `SCHEMA_READY` / `LIVE_WIRED` | Đã apply lên Postgres `aegis`; R7 guard khóa `0016`–`0027` |
| Wave O–P (`F17-Δ25/Δ26`): `wave_o_ui.ts`, `WaveOCharts.tsx`, `wave_p_ui.ts` | `LIB_READY` | Unit test Vitest xanh (`wave_k_p_ui.test.tsx`) |

## 7. Hot-Path & Postgres Promotion (Passes 2–3 — 2026-12-24)

Các module đã nâng cấp từ `LIB_READY`/`SCHEMA_READY` lên **`LIVE_WIRED`**:
- **Go hot-path:** `redact.ScrubPaymentCards` (`#173`) + `CapToolOutput` (`#52`) trong `mcp_tools.go` và `support_bundle.go`; `SlowRPCMiddleware` (`#287`) + `RelayHistoryRing` (`#289`) trên `/api/v1`; `auth.SameSecret` (`#365`), `automation.HasWorkflowCycle` (`#294`), `config.ReconcileSettingsMap` (`#297`), `AcquireRelayFence` (`#151`) trong `system_wiring_routes.go`.
- **Postgres thật (`internal/router/ops_pg_store.go`, `0024`–`0027`):**
  - `run_followup_queue` (`0024`) → `/api/v1/runs/:id/followups*` (`storage: "postgres"`).
  - `approval_cards` (`0024`) → `/api/v1/approvals/cards` (`storage: "postgres"`).
  - `mcp_agent_grants` / `mcp_servers` (`0024`) → `/api/v1/mcp/access/:agentId/:server` (`storage: "postgres"`).
  - `webhook_call_history` (`0024`) → `/api/v1/webhooks/history` (`storage: "postgres"`).
  - `relay_fences` (`0025`) → `POST /api/v1/system/fences/:nodeId` (monotonic `fence_token`).
  - `node_machine_metrics` (`0025`) → `GET/POST /api/v1/system/node-metrics`.
  - `agent_notification_levels` (`0026`) → `/api/v1/agents/:agentId/notifications`.
  - `diagnostic_bundle_records` (`0026`) → ghi row mỗi lần tải `GET /api/v1/system/support-bundle`.
  - `auth_event_journal` (`0027`) → ghi `gateway.boot` + `GET /api/v1/system/auth-journal`.
  - `cluster.DefaultRetentionRules` (`#164`) → goroutine prune lúc boot & mỗi `1h` + `POST /api/v1/system/retention/run`.
- **Node daemon (`node-daemon/daemon.mjs`):** `disk_analysis.mjs`, `owned_runtime_cleanup.mjs`, `ack_batch.mjs`, `swarm_kill.mjs`, `stream_backpressure.mjs`, `arch_p0_wave_k.mjs` (`createRuntimeCircuitBreaker`, `windowsJobObjectConfig`), `arch_p1_wave_m.mjs` (`checkEarlySafety`, `checkListenerBudget`), `arch_p2_wave_n.mjs` (`formatDaemonProcessTitle`), `concurrency_wave_h.mjs` (`detectSystemCaBundle`, `createBusyDbThrottle`, `createPhysicalExitTracker`, `shouldIgnoreWatchPath`), `system_wave_j.mjs` (`shouldEnableCompileCache`).
- **Admin Console (`26 / 26` component mới đã `LIVE_WIRED`):** đã nối nốt `RailPage.tsx` (`Nodes.tsx`), `ConfirmDialog.tsx` (`AppShell.tsx` Sign out), `ReferenceChip.tsx` + `AgentCommandFailure.tsx` (`RunDetail.tsx`), `UiBlockCard.tsx` (`System.tsx` Live Ops & Drain Status + Retention Prune button).

### Giới hạn thật không thể giả lập trên VPS Windows hiện tại
Các module phụ thuộc phần cứng/OS/dịch vụ ngoài (macOS TCC/Keychain, Linux D-Bus Secret Service, Android/iOS emulator, IMAP/SMTP server, Obsidian plugin, WebRTC DataChannel, Bitwarden CLI, SSH multi-host pool) được giữ ở mức **`LIB_READY`** kèm unit test sạch — không nhét mock giả vào pipeline production.

## 8. Tồn đọng hạ tầng bên ngoài (ngoài phạm vi code)
- OpenAI API key của `node_codex_01` đang hết quota (`Quota exceeded`).
- NATS local đang dùng `nats://` plaintext nên `F16 run-event tap` chủ động tắt (fail-closed) cho tới khi bật `tls://` + credentials.
- Các commit local trên `main` chưa được `git push`.
