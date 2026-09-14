# OpenHands Learnings Implementation Plan (F-learnings)

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (- [ ]) syntax for tracking.

**Goal:** Triển khai 13 học hỏi đã đo được từ OpenHands Agent Canvas (và từ phép đối chiếu approval/confirmation) vào AEGIS — mỗi learning thành một task có test cưỡng chế, không học mù.

**Architecture:** 4 phase theo subsystem: A — Gateway/CI (nối dây policy + graph gates + config single-source); B — admin-console (health selection, dedup, server_info, build:lib); C — engine capabilities (auth-probe, mock engine E2E, ACP spike); D — Automations (spec riêng). Learning nào đổi hành vi runtime phải thêm hàng mới vào docs/architecture/load-bearing-rules.md kèm Enforced-by trỏ tới file test tồn tại (meta-rule của repo).

**Tech Stack:** Go 1.27.1 (gateway), Node.js 22 (node-daemon, lint scripts), React 18 + Vite (admin-console), GitNexus CLI 1.6.9 (graph gates), Node --test (integration).

**Spec:**
- docs/architecture/aegis-openhands-learnings.md (bảng đề xuất §10, phụ lục A/B)
- docs/architecture/aegis-openhands-pipeline-comparison.md (§6 kết luận đồ thị; §7.3 phát hiện Evaluate có 0 production caller)

## Global Constraints

- Go 1.27.1; Node >= 22; conventional commits; one commit per task
- T9 lint: không org-name trong file mới (make lint-no-org-names phải pass)
- Migration: up-only, không đổi file đã ship (R7)
- Engine matrix: node-daemon/executors/engine_matrix.mjs đồng bộ với docs/architecture/engine-provider-matrix.md và tests/integration/engine_matrix_test.mjs (R6) — thêm engine nào phải sửa cả 3
- Load-bearing meta-rule: luật mới phải có Enforced-by trỏ tới test thật, nếu không load_bearing_rules_test.mjs fail
- MUST impact({target}) trước khi sửa symbol có caller; detect_changes() trước mỗi commit
- ACP: pin version agent-client-protocol tường minh (OpenHands pin dưới 0.11 vì bản 0.11 phá SDK của họ — học caveat, không theo latest)
- Integration tests dùng testcontainers / gate AEGIS_TEST_PG như plan F10

## File Structure

config/defaults.json                                  (Mới) một nguồn sự thật version/port
internal/router/policy_gate.go                        (Mới) gate allow/ask/deny trước MCP dispatch
internal/router/policy_gate_test.go                   (Mới) unit test gate
deploy/aegis_permissions.yaml                         (Mới) policy mẫu: deny rm -rf, còn lại ask
cmd/gatewayd/main.go                                  (Sửa) LoadPolicyConfig + wire gate
docs/architecture/load-bearing-rules.md               (Sửa) R13, R14, R15
tests/integration/policy_wired_test.mjs               (Mới) R12: Evaluate >= 1 production caller
tests/lint/no_direct_broker_calls.mjs                 (Mới) R13: node-daemon boundary lint
tests/integration/defaults_consistency_test.mjs       (Mới) defaults.json ↔ compose/healthcheck
Makefile                                              (Sửa) lint-no-direct-broker
.github/workflows/ci.yml                              (Sửa) graph-gate job (R15)
admin-console/src/api/node-selection.ts               (Mới) healthy-first + NO_NODE sentinel
admin-console/src/lib/event-dedup.ts                  (Mới) submittedEventIds pattern
admin-console/vite.lib.config.ts                      (Mới) build:lib entrypoints
internal/router/http_router.go                        (Sửa) GET /api/v1/server_info
node-daemon/auth_probe.mjs                            (Mới) auth-probe 10s classify
node-daemon/executors/mock_engine.mjs                 (Mới) mock engine cho E2E
node-daemon/executors/engine_matrix.mjs               (Sửa) rows: authProbe, mock
docs/architecture/engine-provider-matrix.md           (Sửa) đồng bộ matrix (R6)
tests/integration/auth_probe_test.mjs                 (Mới)
tests/integration/mock_dispatch_e2e_test.mjs          (Mới) full pipeline không API key
docs/superpowers/specs/2026-09-15-aegis-acp-spike.md  (Mới) kết quả spike ACP
docs/superpowers/specs/2026-09-15-aegis-f13-automations-design.md (Mới) spec Phase D

---

## Bảng mapping: learning → task

| # | Learning (nguồn) | Task | Phase | Size |
|---|---|---|---|---|
| L1 | Wire declarative policy — Evaluate 0 production caller (pipeline-comparison §7.3) | Task 1 | A | Vừa |
| L2 | Load-bearing rule "policy phải có production caller" | Task 1 (gộp) | A | Nhỏ |
| L3 | Arch-lint test kiểu no-direct-agent-server-calls (learnings §4) | Task 2 | A | Nhỏ |
| L4 | gitnexus check cycle gate vào CI (pipeline-comparison §6.1) | Task 3 | A | Nhỏ |
| L5 | config/defaults.json một nguồn sự thật (learnings #8) | Task 4 | A | Nhỏ |
| L6 | Node health selection + NO_BACKEND sentinel (learnings §3) | Task 5 | B | Nhỏ |
| L7 | Dedup submittedEventIds chống double-submit khi replay (pipeline-comparison §7.4.3) | Task 6 | B | Nhỏ |
| L8 | server_info.runtime_services (learnings Phụ lục A) | Task 7 | B | Nhỏ |
| L9 | build:lib console nhúng Super_App (learnings §6) | Task 8 | B | Nhỏ |
| L10 | Auth-probe: 10s cap, classify, unknown không đoán (learnings §2) | Task 9 | C | Nhỏ |
| L11 | Mock-LLM E2E không đốt token (learnings §5) | Task 10 | C | Vừa |
| L12 | ACP wire strategy + caveat pin version (learnings §2) | Task 11 | C | Vừa |
| L13 | Automations = sản phẩm (learnings §7) | Task 12 | D | Lớn → spec riêng |

---
## PHASE A — Gateway & CI (tuần 1)

### Task 1: Wire declarative permission policy vào MCP dispatch (L1+L2)

**Files:**
- Create: internal/router/policy_gate.go, internal/router/policy_gate_test.go
- Modify: internal/router/mcp_tools.go (RegisterMCPToolRoutes POST handler), cmd/gatewayd/main.go (LoadPolicyConfig + wire), internal/approval/policy.go (thêm helper Decide với ngữ nghĩa nil-config)
- Create: deploy/aegis_permissions.yaml (mẫu), tests/integration/policy_wired_test.mjs
- Modify: docs/architecture/load-bearing-rules.md (dòng R12)

**Interfaces:**
- Consumes: approval.PolicyConfig.Evaluate(tool, command string) Decision (policy.go:111 — đã có, đã test); ApprovalStore.Create (internal/router/approval.go:45); wiring WebhookNotifier sẵn có trong main.go
- Produces: type PolicyGate + func (g *PolicyGate) Wrap(name string, args json.RawMessage) (allowed bool, status int, body any). deny → 403 JSON {"error":"policy_deny","tool":name}; ask → 202 {"approval_id":...,"state":"pending"} (tạo approval + notify webhook qua wiring sẵn có); allow → handler chạy tiếp. approval.Decide(cfg, tool, args): cfg nil (không cấu hình file) → allow, giữ hành vi hiện tại, comment ghi rõ "legacy allow-all until operator configures a policy"; file có → Evaluate.

**Lưu ý trước khi sửa:** chạy impact({target:"Dispatch", repo:"AEGIS", direction:"upstream"}) — Dispatch có 3 callers trong mcp_tools.go. Gate đặt ở RegisterMCPToolRoutes POST handler (TRƯỚC reg.Dispatch) để không đổi signature của MCPRegistry.Dispatch — tránh blast radius.

- [ ] **Step 1: Viết failing test** — policy_gate_test.go, 4 case: (a) nil cfg → allow; (b) rule deny {tool:"shell", match:"rm -rf"} + args chứa rm -rf → 403; (c) rule ask + store fake → 202 + store.Create gọi đúng 1 lần, approval.TaskID = "mcp:" + tool; (d) case-sensitivity: "RM -RF" KHÔNG match rule "rm -rf" (đúng comment trong policy.go)
- [ ] **Step 2: Chạy test thấy FAIL** — go test -race ./internal/router/ -run TestPolicyGate -v
- [ ] **Step 3: Implement policy_gate.go** — gate thuần function, inject ApprovalStore + *approval.PolicyConfig
- [ ] **Step 4: Wire main.go** — cfg, err := approval.LoadPolicyConfig(os.Getenv("AEGIS_PERMISSIONS_PATH")); file không tồn tại → nil + log một dòng "policy: no permissions file, allowing all"; truyền cfg vào RegisterMCPToolRoutes(app, reg, store, cfg)
- [ ] **Step 5: Integration test** policy_wired_test.mjs: (1) grep '.Evaluate(' trong internal/ và cmd/ (file .go, loại _test.go) → >= 1 match (R13); (2) deploy/aegis_permissions.yaml parse được bằng LoadPolicyConfig
- [ ] **Step 6: Cập nhật load-bearing-rules.md** — thêm hàng R12: "Every policy module must have at least one production caller. | A declarative policy that only tests call looks enforced but is not (Evaluate, 2026-09-14). | tests/integration/policy_wired_test.mjs" — chạy node tests/integration/load_bearing_rules_test.mjs phải pass (meta-rule)
- [ ] **Step 7:** make lint test-unit pass → detect_changes() → commit "feat(router): wire declarative permission policy into MCP dispatch (R13)"

### Task 2: node-daemon boundary lint (L3)

**Files:** Create tests/lint/no_direct_broker_calls.mjs; Modify Makefile (target lint-no-direct-broker, thêm vào lint), docs/architecture/load-bearing-rules.md (R14)

**Interfaces:** Produces: script exit 0/1; allowlist (đường dẫn được phép): node-daemon/executors/, node-daemon/agent-run.mjs, node-daemon/container.mjs, node-daemon/env_allowlist.mjs, node-daemon/interceptors/, node-daemon/preflight.mjs, node-daemon/test-fixtures/. Forbidden ngoài allowlist: import node:child_process (spawn engine chỉ ở executors); chuỗi docker (lifecycle container chỉ ở container.mjs); env key khớp /(API_KEY|AUTH_TOKEN|SECRET)/ đọc trực tiếp process.env (secret chỉ qua env_allowlist.mjs).

- [ ] **Step 1: Viết script quét** regex import/call, in file:line vi phạm, exit 1 khi có
- [ ] **Step 2: Chạy trên tree hiện tại** — node tests/lint/no_direct_broker_calls.mjs — với mỗi vi phạm: hoặc đưa vào allowlist (lý do ghi comment) hoặc sửa file (đổi sang module đúng, nhỏ nhất). KHÔNG nới allowlist cho tiện
- [ ] **Step 3: Wire Makefile** — lint-no-direct-broker: gọi script; thêm vào dòng lint
- [ ] **Step 4: R13 row** — "node-daemon engine spawn stays in executors/, container lifecycle in container.mjs, secrets in env_allowlist.mjs. | The daemon is the execution trust boundary; scattered calls evade the container envelope. | tests/lint/no_direct_broker_calls.mjs" — load_bearing_rules_test.mjs pass
- [ ] **Step 5:** make lint pass → detect_changes() → commit "feat(lint): node-daemon boundary lint (R14)"

### Task 3: Graph gates vào CI (L4)

**Files:** Modify .github/workflows/ci.yml (job graph-gate), docs/architecture/load-bearing-rules.md (R15)

- [ ] **Step 1: Thêm job graph-gate** — ubuntu-latest; checkout; cài gitnexus; gitnexus analyze .; gitnexus check; assert cycleCount == 0, fail khi > 0; continue-on-error: false
- [ ] **Step 2: Chạy local trước** — cd /Users/macbook/AI/AEGIS && gitnexus check → cycleCount phải 0 (đang đúng); nếu > 0: sửa cycle trước khi bật gate
- [ ] **Step 3: R14 row** — "Import cycles in any indexed repo stay at zero; gate runs in CI. | One cycle invites the OpenHands pattern (8 cycles); cheap to keep now. | .github/workflows/ci.yml graph-gate job"
- [ ] **Step 4:** commit "ci(graph): zero-import-cycle gate via gitnexus check (R15)"

### Task 4: config/defaults.json — một nguồn sự thật (L5)

**Files:** Create config/defaults.json, tests/integration/defaults_consistency_test.mjs; Modify Makefile (healthcheck đọc defaults), docker-compose.dev.yml (giữ đồng bộ image tag)

Giá trị khởi tạo (đo từ tree hiện tại): {"nats_image":"nats:2.10","nats_client_port":4222,"nats_monitor_port":8222,"gateway_wss_port":8443,"worker_image":"company/aegis-worker:v1.0","nats_url_default":"nats://127.0.0.1:4222","redis_url_default":"redis://127.0.0.1:6379"}

- [ ] **Step 1: Tạo defaults.json** + comment mỗi field một dòng trong config/README.md
- [ ] **Step 2: Test consistency** — defaults_consistency_test.mjs (node --test): parse defaults.json; assert docker-compose.dev.yml chứa nats:2.10, 4222, company/aegis-worker:v1.0; assert healthcheck.mjs default NATS URL khớp nats_url_default. Drift → fail
- [ ] **Step 3: Makefile** — healthcheck export AEGIS_NATS_URL từ defaults.json qua node -p require('./config/defaults.json').nats_url_default (env cũ vẫn override)
- [ ] **Step 4:** make test-integration pass → commit "feat(config): single-source ports/image in config/defaults.json"

---
## PHASE B — admin-console (tuần 2)

### Task 5: Node healthy-first selection + sentinel (L6)

**Files:** Create admin-console/src/api/node-selection.ts + admin-console/src/api/node-selection.test.ts; Modify nơi console chọn node hiển thị (xác định tên store thật lúc thực thi)

**Interfaces:** Produces selectActiveNode(nodes: NodeInfo[]): NodeInfo | typeof NO_NODE — healthy-first (last_heartbeat_at tươi < 30 giây được ưu tiên), fallback bất kỳ node nào, NO_NODE sentinel KHÔNG BAO GIỜ được persist (assert localStorage.setItem không nhận sentinel).

- [ ] **Step 1: Failing test** — 4 case: dead-node-đứng-đầu → chọn node healthy phía sau; tất cả dead → NO_NODE; list rỗng → NO_NODE; sentinel bị chặn khỏi storage
- [ ] **Step 2: Implement + wire vào UI list node**
- [ ] **Step 3:** npm run test pass
- [ ] **Step 4:** detect_changes() → commit "feat(console): healthy-first node selection with NO_NODE sentinel"

### Task 6: SSE replay dedup (L7)

**Files:** Create admin-console/src/lib/event-dedup.ts + test; Modify admin-console/src/components/EventStream.tsx (dedup theo event.id trước khi append)

- [ ] **Step 1: Failing test** — replay cùng id 3 lần → store chỉ giữ 1; id khác → giữ
- [ ] **Step 2: implement**
- [ ] **Step 3:** commit "feat(console): dedup streamed events against SSE replay"

### Task 7: GET /api/v1/server_info (L8)

**Files:** Modify internal/router/http_router.go (thêm handler), tests/unit/gateway/http_router_test.go (thêm case)

**Interfaces:** Produces GET /api/v1/server_info → JSON {"version": "<git describe>", "runtime_services": {"bus":"nats-jetstream","queue":"asynq/redis","ledger":"postgres","console":"<admin-console version>"}} — route phải sau auth middleware (R1: mọi surface trừ /healthz phải auth).

- [ ] **Step 1: Failing test** — case mới: 200 + JSON khớp schema khi auth; 401 khi không auth
- [ ] **Step 2: implement handler**
- [ ] **Step 3:** go test ./tests/unit/gateway/ pass
- [ ] **Step 4:** commit "feat(gateway): server_info advertises runtime services"

### Task 8: build:lib admin-console (L9)

**Files:** Create admin-console/vite.lib.config.ts; Modify admin-console/package.json (script build:lib + exports ./events, ./nodes, ./version)

- [ ] **Step 1: vite lib mode** — entry: EventStream + node list + i18n; formats: es; external: react
- [ ] **Step 2:** npm run build:lib ra dist-lib + type declarations
- [ ] **Step 3: smoke test** — HTML tĩnh (JSDOM) import từ dist-lib, render EventStream với event mẫu
- [ ] **Step 4:** commit "feat(console): library build for embedding (build:lib)"

---

## PHASE C — Engine capabilities (tuần 3)

### Task 9: Auth-probe preflight (L10)

**Files:** Create node-daemon/auth_probe.mjs + node-daemon/test-fixtures/auth_probe_test.mjs; Modify node-daemon/executors/engine_matrix.mjs (thêm authProbe per engine), node-daemon/daemon.mjs (gọi trước spawn), node-daemon/preflight.mjs, docs/architecture/engine-provider-matrix.md (cột mới — R6: phải đồng bộ, engine_matrix_test.mjs sẽ cưỡng chế)

**Interfaces:** Produces probeAuthStatus(engine, options {timeoutMs: 10000}) → {status: "authenticated" | "unauthenticated" | "unknown", detail}. Probe commands học từ OpenHands acp-service — claude: "claude auth status --json" (đọc JSON, KHÔNG tin exit code vì CLI exit non-zero khi logged out); codex: "codex login status" (gộp stdout+stderr vì nó ghi stderr); agy/qodercli/deepseek/mock: unknown, không probe. Timeout → unknown. Auth probe là HINT: unknown KHÔNG chặn dispatch (fail-closed vẫn thuộc R8 preflight binary).

- [ ] **Step 1: Failing test fixture** — fake spawn: JSON claude-style → authenticated; text "not logged in" ở stderr → unauthenticated; timeout → unknown
- [ ] **Step 2: Implement auth_probe.mjs** — classify là thuần function tách riêng để test không cần spawn thật
- [ ] **Step 3: engine_matrix + daemon wiring** — preflight emit run.auth_probe {engine, status} vào envelope; unknown chỉ log + event, KHÔNG chặn (quyết định ghi comment)
- [ ] **Step 4: Đồng bộ engine-provider-matrix.md** — thêm cột auth_probe → node tests/integration/engine_matrix_test.mjs pass
- [ ] **Step 5:** commit "feat(daemon): engine auth-probe with unknown-does-not-guess"

### Task 10: Mock engine + keyless E2E (L11)

**Files:** Create node-daemon/executors/mock_engine.mjs, tests/integration/mock_dispatch_e2e_test.mjs; Modify node-daemon/executors/engine_matrix.mjs (row mock: placement host, provider mock, wire_api none, resume in-process), docs/architecture/engine-provider-matrix.md (§1 + §2 + §3), .github/workflows/ci.yml (job mock-e2e)

**Interfaces:** Produces mock engine đọc AEGIS_MOCK_SCRIPT (mảng event: message.delta, tool.invoked, approval.requested, run.completed) → phát stdout đúng lớp wrapper parse được. E2E assertion: POST /api/v1/tasks → SSE nhận >= 4 event với seq tăng strictly (R2) → run.completed. 0 API key, 0 network ngoài host.

- [ ] **Step 1: mock engine script** — emit theo script, exit 0
- [ ] **Step 2: matrix row + doc sync** — engine_matrix_test pass
- [ ] **Step 3: E2E test** — make test-integration pass, không cần engine thật
- [ ] **Step 4: CI job mock-e2e**
- [ ] **Step 5:** commit "feat(daemon): mock engine enables keyless full-pipeline E2E"

### Task 11: ACP spike (L12)

**Files:** Create docs/superpowers/specs/2026-09-15-aegis-acp-spike.md, scripts/spikes/acp_probe.mjs (throwaway, không vào production path)

- [ ] **Step 1: Cài agent-client-protocol (PIN version, không latest) trong sandbox tạm**
- [ ] **Step 2: Handshake JSON-RPC stdio với >= 1 ACP agent**
- [ ] **Step 3: Map 3 event kinds → envelope** (message/delta/tool-call) + thử resume session
- [ ] **Step 4: Viết findings** — khuyến nghị: wire strategy acp trong engine_matrix (placement/env/session semantics) hay standalone adapter; risk pin version
- [ ] **Step 5:** commit "docs(spike): acp feasibility findings". KHÔNG production-hoá trong plan này — task riêng sau khi spike có kết luận.

---

## PHASE D — Automations (spec bridge)

### Task 12: Viết spec F13 Automations (L13)

**Files:** Create docs/superpowers/specs/2026-09-15-aegis-f13-automations-design.md

- [ ] **Step 1: Spec phải chốt:** trigger model (cron / webhook / event-subscription); storage (migration 0015_automations.sql — up-only R7); scheduler (Asynq scheduled → DispatchTask — tái dùng điểm tắc duy nhất hiện có fan-in 12); approval coupling (automation KHÔNG bypass HITL — risk_class vẫn qua policy gate Task 1); idempotency + budget coupling (§10.4 cứng cho agent-triggered); console page (dùng Task 8 build:lib); SLO + failure matrix kiểu §21
- [ ] **Step 2: Review + commit** "docs(spec): F13 automations design". Plan triển khai F13 viết riêng theo writing-plans sau khi spec được duyệt.

---

## Không học từ OpenHands (non-goals — giữ nguyên thiết kế AEGIS)

| Đừng học | Vì sao (bằng chứng đo được) |
|---|---|
| Context resolution 9 bước mỗi render | Chi phí thật của multi-backend client-side; AEGIS giải ở dispatch bằng capability token + envelope meta, một lần |
| LLM analyzer THAY rule tĩnh | Rule deterministic đúng cho doanh nghiệp; chỉ thêm risk_hint sau nếu cần (§7.4.2) |
| Client-side làm source of truth run | Node/gateway + envelope durable (R2/R10) mạnh hơn — OpenHands chỉ có client reconnect |
| 26 store Zustand rải rác | OpenHands có 6 cluster cohesion < 0,56 và 8 import cycles là hệ quả trực tiếp |

## Thứ tự triển khai & kích thước

| Tuần | Phase | Tasks | Deliverable kiểm chứng được |
|---|---|---|---|
| 1 | A | 1–4 | make all xanh; R13/R14/R15 vào load-bearing table; policy gate chặn rm -rf qua MCP |
| 2 | B | 5–8 | console nhúng được (build:lib); node chết không được chọn; server_info có runtime_services |
| 3 | C | 9–11 | auth-probe emit event; E2E full pipeline KHÔNG API key chạy CI; spike ACP có kết luận |
| 4 | D | 12 | spec F13 duyệt → plan riêng |

**Rủi ro chính:**
- Task 1 đổi hành vi MCP POST — chạy impact trước; AEGIS_PERMISSIONS_PATH rỗng = allow-all (legacy) nên rollout an toàn
- Task 9/10 sửa engine matrix — R6 ép đồng bộ 3 chỗ (module + doc + test), đừng quên
- Task 3 bật cycle gate — AEGIS đang 0 cycle, chỉ cần giữ; nếu > 0 thì sửa trước khi merge