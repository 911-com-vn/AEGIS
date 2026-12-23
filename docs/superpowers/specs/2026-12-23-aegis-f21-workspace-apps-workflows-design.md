# F21 — Workspace Business Systems, Workflow DX & Security Scan (Zite-inspired)

> **Ngày:** 2026-12-23 · **Spec-Rev:** `2026-12-23.2` · **Impl-Rev:** `⬜ Chưa implement` · **Phase:** F21
> **Contract anchor:** [2026-12-21-aegis-software-factory-spec-index.md](./2026-12-21-aegis-software-factory-spec-index.md) — D1–D7, §3
> **Nguồn tham khảo:** Zite Help Center (`zite.com/help/home` — Workspaces, Database, Automations, Agent Modes, Integrations 3-tier, Security Scans, Backups, Safe Clone, n8n/Make/Zapier)
> **Phụ thuộc:** F15 (`0016`), F16 (`0017`), F17 (`0018`), F18 (`0019`), F19 (`0020`), F20 (`0021`), F17–F20 Deltas (`0022`)
> **Migration:** `db/migrations/0023_workspace_apps_workflows.sql` (up-only, 1 transaction — R7; không sửa `0016`–`0022`)

> [!NOTE]
> Vì **F20** đã được dùng cho *Self-improvement + Metrics + Artifacts/Preview* (`2026-12-21-aegis-f20-self-improvement-metrics-design.md`, migration `0021`), phần học hỏi tổng thể từ Zite được tách thành phase **F21** để giữ nguyên toàn bộ contract và đánh số migration hiện có.

## 0. TL;DR

Biến mỗi `workspace_id` của AEGIS thành một nền tảng **Business System** theo tinh thần Zite nhưng giữ nguyên 6 nguyên tắc lõi **N1–N6** và quản trị **D7**:

1. **4 Agent Mode Presets (`chat | plan | build | auto`)** ánh xạ trực tiếp sang cơ chế AEGIS có sẵn (`readonly`, artifact `plan` + gate, Profile B + Approval Broker, Profile B sandbox + budget cứng).
2. **3-Tier Integration Registry (`Org → Workspace → App/Factory`)**: quản lý credential/OAuth tập trung ở tầng Org, admin cấp quyền cho Workspace, từng Factory/App chỉ chọn cấu hình (channel, repo, spreadsheet ID) — **không bao giờ** thấy secret thật (khớp Egress Broker F17 `W14`).
3. **Workspace Dynamic Data Plane (Opt-in per workspace)**: bảng/record/field động cô lập theo `workspace_id` (metadata + JSONB có index GIN, import CSV/Sheets, tách rõ các kiểu tất định `formula | lookup | rollup | user | auto_id` khỏi **`ai_autofill`**; AI field mặc định `auto_run: false` + chế độ **Test on Sample 3–5 record** dùng `tier:mini` của F17 `W16`, **data-change trigger** `db_change` đẩy sang F19, **Named DB Backups + Safety Backup trước khi Restore**).
4. **Safe Workspace Clone / Export Bundle**: nhân bản/export workspace kèm công tắc tách biệt `copy_records` & `copy_history`; mọi automation trong bản clone mặc định `unpublished` (`enabled=false`, F19 `D19.12`).
4. **Workspace Security Scan**: dùng worker `readonly` + scorer F18 để quét app/factory/automation, lưu findings (`critical|high|medium|low`), hiển thị trên console kèm nút **Fix** (tạo work item Profile B) hoặc **Ignore / Reopen** (ghi lý do vào audit ledger).
5. **App Preview & Publish Hosting (hoàn thiện F20.1)**: proxy có xác thực cho `preview_url` + publish app/portal nội bộ hoặc public theo `access_scope`.
6. **Workflow Replay/Resume & Outbound Connectors (n8n/Make/Zapier)**: mở rộng F19/F16 để resume từ stage lỗi (tái sử dụng output các stage đã `succeeded`), test run bằng *last real delivery*, và outbound webhook cho các công cụ tự động hóa ngoài.

## 1. Mục tiêu & phạm vi

### 1.1 Mục tiêu đo được

| # | Mục tiêu | Ngưỡng |
|---|---|---|
| Z1 | Tạo bảng động + import CSV → query qua REST/MCP có workspace isolation | Cross-workspace trả `404`; import 10k dòng ≤ 10s |
| Z2 | AI autofill field khi record thay đổi | Chạy async qua Asynq, trừ budget `tsk_`, lỗi AI không làm hỏng thao tác ghi record |
| Z3 | 3-tier integration binding | App/Factory không thể đọc giá trị secret; chỉ Org admin được map connection → workspace |
| Z4 | Security Scan | Finding có severity + đường dẫn file; bấm **Fix** tạo `wi_` mới gắn `finding_id`; bấm **Ignore** bắt buộc có lý do + audit |
| Z5 | Resume từ stage lỗi | Work item retry với `resume_from_stage` bỏ qua stage đã `succeeded` (0 lần chạy lại stage cũ) |

### 1.2 Trong / ngoài phạm vi (v1)

- **In:** 3-tier integration bindings; 4 agent mode presets; Dynamic DB (tables/fields/records/views/AI fields/CSV import/db_change outbox); Security Scan findings + Fix/Ignore/Reopen; Outbound Webhook subscriptions (cho n8n/Make/Zapier); `resume_from_stage` contract phối hợp F16/F19; F20.1 Preview URL proxy spec.
- **Out:** Kéo-thả UI no-code builder đầy đủ; custom domain SSL automation (chỉ khai báo host mapping cho reverse proxy); đồng bộ 2 chiều push thẳng `main` không qua PR (giữ D7: merge vẫn qua PR/branch protection); tự viết 60+ native connectors trong core (dùng webhook/n8n/Make/Zapier cho phần đuôi dài).

## 2. Quyết định kiến trúc (F21-D1 → F21-D7)

| ID | Quyết định | Hệ quả |
|---|---|---|
| **F21-D1** | **Không nhúng nghiệp vụ doanh nghiệp vào core (N6)** | Dynamic DB nằm trong package tách biệt `internal/workspace/data/`; chỉ lưu schema động theo `workspace_id`, không hardcode tên bảng nghiệp vụ. |
| **F21-D2** | **Dùng lại hạ tầng run/budget/approval hiện có** | AI autofill field, Security Scan và nút Fix đều đi qua `queue.Enqueue` / `workitem.Service.Create` / `TaskBudget` — không tạo hệ job AI song song. |
| **F21-D3** | **3-Tier Integrations tách khỏi Definition Git** | `org_connections` giữ secret ref (Vault/env/encrypted KMS); `workspace_connections` do Org admin cấp; Factory/App chỉ tham chiếu `connection_alias` trong `x-aegis.connections`. |
| **F21-D4** | **Agent Mode là preset UX, không bypass policy** | `chat` = `profile: readonly`; `plan` = sinh artifact `plan` + dừng tại gate; `build` = Profile B + Approval Broker cho `write.shared`/`destructive`; `auto` = Profile B sandbox cô lập + budget cứng (vẫn **chặn** `destructive` theo S4/S7). |
| **F21-D5** | **AI Field & `db_change` fail-open cho thao tác ghi chính** | Transaction ghi record luôn commit độc lập; AI autofill và phát event `db_change` chạy qua outbox async sau commit (theo N3). |
| **F21-D6** | **Security Scan read-only, không tự chặn publish mặc định** | Worker scan chạy với `profile: readonly`; findings xếp theo severity; người duyệt quyết định *Fix*, *Ignore* (kèm lý do) hoặc *Reopen*. |
| **F21-D7** | **Step Output Reuse khi Resume** | `resume_from_stage` chỉ cho phép khi `definition_snapshot_id` không đổi; các stage trước đó phải ở trạng thái `succeeded` và được gắn cờ `reused: true` trong run history. |
| **F21-D8** | **Tất định trước, AI sau + AI Field Test-on-Sample** | Các phép tính lặp lại dùng `formula\|lookup\|rollup\|auto_id` (0 token). Field `ai_autofill` mặc định `model: "tier:mini"` (F17 `W16`) và `auto_run: false`; phải hỗ trợ chạy thử trên 3–5 record mẫu trước khi bật auto-run trên toàn bảng. |
| **F21-D9** | **Named DB Snapshots & Safety Backup trước Restore** | Trước khi agent chạy bulk import/update trên `ws_records`, tự chụp snapshot `pre_agent_bulk_<run_id>`. Mọi thao tác restore phải cho preview trước và **tự tạo một safety snapshot** ngay trước khi ghi đè. |

## 3. Mapping 4 Agent Mode Presets (F21-D4)

| Mode | Mục đích | Profile / Isolation | Approval Broker | Budget |
|---|---|---|---|---|
| `chat` | Hỏi đáp, tra cứu, giải thích | `readonly` (không ghi repo/DB) | Không áp dụng | `max_usd_per_task` mặc định nhỏ |
| `plan` | Khảo sát & lập kế hoạch trước khi sửa | `readonly` + bắt buộc xuất artifact `plan` | Dừng tại `factory.gate` chờ người duyệt plan | Trần lập kế hoạch |
| `build` | Thực thi có điểm kiểm soát | Profile B + worktree | Hỏi duyệt cho `write.shared` & `destructive` | Trần work item |
| `auto` | Thực thi tự động ít gián đoạn | Profile B + sandbox cô lập (`isolation` F17) | Tự chạy thay đổi thường; **vẫn bắt buộc duyệt `destructive`** (S4/S7) | Trần cứng, hết là `blocked` |

## 4. Mô hình dữ liệu — `db/migrations/0023_workspace_apps_workflows.sql`

```sql
-- 0023_workspace_apps_workflows.sql — F21 (up-only, 1 transaction, R7).

-- 1) 3-Tier Integration Registry (Org -> Workspace -> App/Factory)
CREATE TABLE IF NOT EXISTS org_connections (
    id              TEXT PRIMARY KEY,                 -- conn_<ULID>
    tenant_id       TEXT NOT NULL,
    provider        TEXT NOT NULL,                    -- github|linear|slack|google_sheets|...
    display_name    TEXT NOT NULL,
    auth_kind       TEXT NOT NULL CHECK (auth_kind IN ('oauth2','api_key','webhook_secret','app_install')),
    secret_ref      TEXT NOT NULL,                    -- trỏ vault/env; KHÔNG lưu plaintext secret
    status          TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','expired','revoked','error')),
    last_error      TEXT,
    created_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS workspace_connections (
    id              TEXT PRIMARY KEY,                 -- wconn_<ULID>
    workspace_id    TEXT NOT NULL,
    connection_id   TEXT NOT NULL REFERENCES org_connections(id) ON DELETE CASCADE,
    alias           TEXT NOT NULL,                    -- tên ngắn dùng trong factory/app
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    granted_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, alias)
);

-- 2) Workspace Dynamic Database (opt-in per workspace)
CREATE TABLE IF NOT EXISTS ws_tables (
    id              TEXT PRIMARY KEY,                 -- wtbl_<ULID>
    workspace_id    TEXT NOT NULL,
    slug            TEXT NOT NULL,                    -- ^[a-z][a-z0-9_]{0,63}$
    display_name    TEXT NOT NULL,
    schema_version  INT NOT NULL DEFAULT 1,
    access_policy   JSONB NOT NULL DEFAULT '{}'::jsonb, -- role/field-level rules
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    UNIQUE (workspace_id, slug)
);

CREATE TABLE IF NOT EXISTS ws_fields (
    id              TEXT PRIMARY KEY,                 -- wfld_<ULID>
    table_id        TEXT NOT NULL REFERENCES ws_tables(id) ON DELETE CASCADE,
    name            TEXT NOT NULL,
    field_type      TEXT NOT NULL CHECK (field_type IN ('text','number','boolean','date','select','link','lookup','rollup','formula','user','auto_id','file','ai_autofill')),
    config          JSONB NOT NULL DEFAULT '{}'::jsonb, -- options, link/lookup/rollup/formula expr, auto_id prefix, ai_prompt/model(default tier:mini)/auto_run(default false)/trigger_fields
    required        BOOLEAN NOT NULL DEFAULT FALSE,
    UNIQUE (table_id, name)
);

CREATE TABLE IF NOT EXISTS ws_records (
    id              TEXT PRIMARY KEY,                 -- wrec_<ULID>
    workspace_id    TEXT NOT NULL,
    table_id        TEXT NOT NULL REFERENCES ws_tables(id) ON DELETE CASCADE,
    data            JSONB NOT NULL DEFAULT '{}'::jsonb,
    version         INT NOT NULL DEFAULT 1,
    created_by      TEXT NOT NULL,
    updated_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ws_records_data_gin ON ws_records USING GIN (data);
CREATE INDEX IF NOT EXISTS ws_records_table_updated_idx ON ws_records (table_id, updated_at DESC);

-- Outbox cho trigger db_change (F19) & AI autofill field
CREATE TABLE IF NOT EXISTS ws_change_outbox (
    id              BIGSERIAL PRIMARY KEY,
    workspace_id    TEXT NOT NULL,
    table_id        TEXT NOT NULL,
    table_slug      TEXT NOT NULL,
    record_id       TEXT NOT NULL,
    op              TEXT NOT NULL CHECK (op IN ('insert','update','delete')),
    previous_data   JSONB,
    new_data        JSONB,
    processed_at    TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ws_change_outbox_pending_idx ON ws_change_outbox (id) WHERE processed_at IS NULL;

-- Named DB Backups & Safety Snapshots (F21-D9)
CREATE TABLE IF NOT EXISTS ws_db_snapshots (
    id              TEXT PRIMARY KEY,                 -- wbsnap_<ULID>
    workspace_id    TEXT NOT NULL,
    name            TEXT NOT NULL,
    kind            TEXT NOT NULL CHECK (kind IN ('manual','pre_agent_bulk','pre_restore_safety')),
    table_count     INT NOT NULL DEFAULT 0,
    record_count    INT NOT NULL DEFAULT 0,
    storage_key     TEXT NOT NULL,                    -- blob JSONL/zstd trong BlobStore
    created_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS ws_db_snapshots_ws_idx ON ws_db_snapshots (workspace_id, created_at DESC);

-- 3) Outbound Webhook Subscriptions (n8n / Make / Zapier / ERP)
CREATE TABLE IF NOT EXISTS outbound_webhooks (
    id              TEXT PRIMARY KEY,                 -- owh_<ULID>
    workspace_id    TEXT NOT NULL,
    target_url      TEXT NOT NULL,                    -- chỉ https:// (trừ loopback dev); chống SSRF
    event_types     TEXT[] NOT NULL,                  -- vd: work_item.completed, db.record.updated
    secret_ref      TEXT NOT NULL,                    -- dùng ký X-AEGIS-Signature: v1=
    enabled         BOOLEAN NOT NULL DEFAULT TRUE,
    created_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

-- 4) Workspace Security Scans & Findings
CREATE TABLE IF NOT EXISTS workspace_security_scans (
    id              TEXT PRIMARY KEY,                 -- sscan_<ULID>
    workspace_id    TEXT NOT NULL,
    factory_id      TEXT,
    run_id          TEXT,                             -- run_ readonly worker
    status          TEXT NOT NULL DEFAULT 'queued' CHECK (status IN ('queued','running','completed','failed')),
    counts          JSONB NOT NULL DEFAULT '{}'::jsonb, -- {critical,high,medium,low,ignored}
    started_by      TEXT NOT NULL,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    completed_at    TIMESTAMPTZ
);

CREATE TABLE IF NOT EXISTS security_findings (
    id              TEXT PRIMARY KEY,                 -- sfind_<ULID>
    scan_id         TEXT NOT NULL REFERENCES workspace_security_scans(id) ON DELETE CASCADE,
    workspace_id    TEXT NOT NULL,
    severity        TEXT NOT NULL CHECK (severity IN ('critical','high','medium','low')),
    rule_id         TEXT NOT NULL,
    title           TEXT NOT NULL,
    description     TEXT NOT NULL,
    file_path       TEXT,
    line_no         INT,
    status          TEXT NOT NULL DEFAULT 'open' CHECK (status IN ('open','fixing','fixed','ignored')),
    fix_work_item_id TEXT,                            -- wi_ khi bấm Fix
    ignore_reason   TEXT,
    updated_by      TEXT,
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
CREATE INDEX IF NOT EXISTS security_findings_ws_status_idx ON security_findings (workspace_id, status, severity);
```

## 5. Luồng chính

### 5.1 Data-Change Trigger (`db_change`) & AI Autofill Field
1. Ghi/sửa/xoá record trong `ws_records` → trong **cùng transaction**, insert `ws_change_outbox` (`previous_data`, `new_data`, `op`).
2. Dispatcher async (`workspace:outbox`) đọc các dòng chưa xử lý:
   - Nếu bảng có field `ai_autofill` mà `trigger_fields` thay đổi → enqueue job AI (trừ budget `tsk_ws:<workspace_id>:<record_id>`, chống vòng lặp bằng cờ `skip_ai_fields` trên bản cập nhật tự động của AI).
   - Phát event `db.record.<op>` tới F19 `automation` engine (cho `trigger_kind = 'db_change'`) và `outbound_webhooks` (ký HMAC `X-AEGIS-Signature: v1=`).
3. Đánh dấu `processed_at = NOW()`. Lỗi AI/webhook **không** rollback dữ liệu record (F21-D5).

### 5.2 Workspace Security Scan & Remediation
1. User có quyền editor bấm **Scan workspace** (`POST /api/v1/workspaces/{id}/security-scans`) → tạo `workspace_security_scans` và dispatch worker `profile: readonly` (cùng F18 scorer nếu có).
2. Worker trả JSON findings (đã validate schema) → ghi `security_findings`, cập nhật `counts`.
3. User xử lý trên console:
   - **Fix / Fix all:** tạo `wi_` (F16) gắn `fix_work_item_id`, chuyển finding sang `fixing`.
   - **Ignore:** bắt buộc nhập `reason`, chuyển sang `ignored`, ghi audit `security.finding.ignored`.
   - **Reopen:** chuyển lại `open`, ghi audit `security.finding.reopened`.

### 5.3 App Preview & Publish Proxy (mở rộng F20.1)
- Route proxy: `/preview/{art_id}/*` kiểm tra bearer/session cookie theo `artifacts.meta.scope` (`private` = chỉ creator/admin; `team` = thành viên workspace; `public` = chỉ khi admin publish rõ ràng).
- Chỉ forward tới tunnel nội bộ của sandbox/app runtime đã đăng ký — không proxy URL tuỳ ý (chống SSRF).

### 5.4 Outbound Webhooks cho n8n / Make / Zapier
- Mọi sự kiện `work_item.*`, `db.record.*`, `security_scan.completed` đều có thể đăng ký qua `outbound_webhooks`.
- Payload ký HMAC-SHA256 (`X-AEGIS-Signature: v1=<hex>`), retry 5 lần với exponential backoff, chặn IP private/loopback ở production (chống SSRF).

## 6. API Surface (sau auth + audit group `/api/v1`, R1)

| Nhóm | Route | Ghi chú |
|---|---|---|
| **3-Tier Integrations** | `GET/POST /api/v1/org/connections` · `GET/POST /api/v1/workspaces/{id}/connections` | Không bao giờ trả `secret_ref` giá trị thật |
| **Dynamic DB** | `GET/POST /api/v1/workspaces/{id}/tables` · `POST .../tables/{slug}/import` · `GET/POST/PATCH/DELETE .../tables/{slug}/records` · `POST .../fields/{fid}/test-sample` | Cross-workspace → `404`; phân quyền `access_policy`; `test-sample` chạy thử 3–5 record trước khi bật `auto_run` |
| **DB Backups & Safe Clone** | `GET/POST /api/v1/workspaces/{id}/db-snapshots` · `POST .../db-snapshots/{sid}/restore` · `POST /api/v1/workspaces/{id}/clone` | `restore` hỗ trợ `preview: true` và luôn chụp `pre_restore_safety`; `clone` nhận `copy_records`, `copy_history`, automation mới mặc định `unpublished` |
| **Outbound Webhooks** | `GET/POST/DELETE /api/v1/workspaces/{id}/outbound-webhooks` | Kiểm tra allowlist HTTPS / chống SSRF |
| **Security Scans** | `POST /api/v1/workspaces/{id}/security-scans` · `GET .../security-scans/{scan_id}` · `POST .../findings/{fid}/fix\|ignore\|reopen` | `fix` gọi `workitem.Service.Create` |
| **MCP Tools (tuỳ chọn)** | `aegis_ws_table_list` · `aegis_ws_record_query` · `aegis_ws_record_upsert` | Đều đi qua PolicyGate R13 + workspace scope từ token |

## 7. Ma trận lỗi & bảo mật

| Tình huống | HTTP / Mã lỗi | Ứng xử |
|---|---|---|
| Cross-workspace truy cập table/record/scan/connection | `404 not_found` | Không lộ tồn tại tài nguyên |
| Outbound webhook trỏ IP nội bộ / non-HTTPS (prod) | `422 ssrf_blocked` | Từ chối đăng ký và từ chối lúc gửi |
| AI autofill gây vòng lặp update record | Bỏ qua | `skip_ai_fields=true` khi AI ghi lại record |
| `Ignore` finding thiếu lý do | `400 reason_required` | Không đổi trạng thái finding |
| `org_connections` hết hạn/revoked | Trigger F19 → `paused_connection` | UI hiện *Reconnect → Try again* |
| Agent gọi `auto` mode gặp lệnh `destructive` | Approval Broker (S4/S7) | Vẫn chặn và yêu cầu người thật duyệt |

## 8. Test plan & Acceptance criteria

- [ ] `0023_workspace_apps_workflows.sql` up-only, 1 transaction, bootstrap DB sạch; `go test -race ./...` xanh.
- [ ] **3-tier isolation (R33):** App/Factory/API không trả secret value; non-admin không cấp được `org_connections` vào workspace khác.
- [ ] **Dynamic DB + `db_change` + Backups:** hỗ trợ đủ `formula|lookup|rollup|user|auto_id|ai_autofill`; `ai_autofill` mặc định `auto_run=false`, `test-sample` chạy tối đa 5 record; `restore` luôn tạo `pre_restore_safety`; `clone` giữ mọi automation ở trạng thái `unpublished`.
- [ ] **Security Scan (R34):** worker chạy `readonly`; `fix` tạo `wi_` qua `workitem.Service.Create`; `ignore` bắt buộc có lý do + audit ledger.
- [ ] **Outbound Webhooks:** HMAC hợp lệ, retry backoff, chặn SSRF (`127.0.0.1`, `169.254.169.254`, `10.0.0.0/8`).
- [ ] **Agent Mode Presets (R35):** `chat` và `plan` không thể ghi worktree; `auto` vẫn chặn `destructive` qua Approval Broker.

## 9. Task breakdown (ước lượng ~16–18 người-ngày)

| # | Việc | Est | Phụ thuộc |
|---|---|---|---|
| T1 | Migration `0022` + stores (`org_connections`, `workspace_connections`, `ws_*`, `outbound_webhooks`, `security_findings`) | 2d | F15–F20 |
| T2 | 3-Tier Integration API + bind vào Egress Broker (F17 `W14`) + `paused_connection` hook (F19) | 2d | T1, F17, F19 |
| T3 | Dynamic DB CRUD + CSV import + `ws_change_outbox` + AI autofill worker | 3.5d | T1 |
| T4 | `db_change` bridge sang F19 automation engine + Outbound Webhooks (HMAC + SSRF guard) | 2d | T3, F19 |
| T5 | Workspace Security Scan orchestrator + Fix/Ignore/Reopen API + console screen | 2.5d | T1, F16, F18 |
| T6 | 4 Agent Mode Presets trên console + enforcement tại Gateway/Dispatch | 1.5d | F16, F17 |
| T7 | Preview URL Proxy (hoàn thiện F20.1) + auth cookie/scope | 2d | F20 |
| T8 | Integration tests + load-bearing rules R33–R35 + docs | 1.5d | all |

## 10. Câu hỏi mở

1. **Dynamic DB storage:** bắt đầu với bảng chung `ws_records` (JSONB + GIN index) cho gọn, hay tạo PostgreSQL schema riêng từng workspace (`ws_<slug>`) để hỗ trợ SQL báo cáo trực tiếp cho Profile A?
2. **CSV/Sheets Import:** v1 chỉ hỗ trợ upload CSV, hay tích hợp đọc thẳng Google Sheets qua `org_connections`?
3. **Preview URL public:** có cho phép chế độ `public` (không đăng nhập) ngay v1 không, hay chỉ `private | team` nội bộ?
