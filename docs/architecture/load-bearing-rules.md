# AEGIS Load-Bearing Invariants

> **Thẩm quyền duy nhất.** Đây là danh sách các bất biến mà thay đổi chúng là phá vỡ kiến
> trúc, không phải một tuỳ chọn. Mỗi luật phải có cột `Enforced by` trỏ tới **một hoặc
> nhiều artifact cưỡng chế tồn tại thật** (test / script / file schema).
>
> **Quy tắc của chính bảng này (meta-rule):** nếu một bất biến đáng lẽ là load-bearing
> mà bạn **không** đặt tên được nơi cưỡng chế, thì hoặc thêm gate, hoặc bỏ ra khỏi danh
> sách — không để một luật *được* tuyên bố nhưng *không* được bảo vệ. `tests/integration/
> load_bearing_rules_test.mjs` đọc chính file này và fail nếu một luật thiếu `Enforced by`
> hoặc nếu nơi cưỡng chế trỏ tới file không tồn tại.
>
> Vì sao phải gom: ba lần trong một phiên gặp đúng lớp lỗi này — spec F9.1 nói code có
> `Inspector` nhưng không có; matrix nói `hook` cho claude nhưng daemon chạy `wrapper`;
> preflight binary chỉ ở CI chứ không ở dispatch. Tất cả đều là *bất biến dàn trải trong văn
> xuôi không ai đọc hết*. Trang này là chỗ duy nhất để tuyên bố chúng.

## Load-Bearing Invariants

| ID | Rule | Load-bearing because | Enforced by |
|---|------|----------------------|-------------|
| R1 | No unauthenticated HTTP surface except /healthz (S3). | A public endpoint is a hole in the S3 invariant; every API path must be behind auth. | tests/authz/anonymous_blocked_test.go |
| R2 | Envelope `seq` is strictly increasing within a run_id. | `seq` is the resume basis for SSE via Last-Event-ID (§8.2); a reset breaks replay. | tests/integration/event_seq_monotonic_test.mjs |
| R3 | audit_ledger is append-only: rows are never updated or deleted (S6). | The prev_hash chain is the chain of trust; mutation breaks every VerifyChain. | db/migrations/0005_audit_ledger.sql, db/migrations/0010_audit_chain_integrity.sql, tests/integration/migration_test.go |
| R4 | Core code carries no org-specific tokens or names (T9): credentials come from deployment env. | Hard-coded credentials in git history were a real incident; core must stay org-neutral. | tests/lint/no_org_names_in_core.sh |
| R5 | The daemon derives its execution plan from the interceptor table (planDispatch), never from a second source. | The matrix was green while the daemon ran wrapper for every engine; a second source can drift. | tests/integration/dispatch_plan_test.mjs |
| R6 | node-daemon engine matrix is the source of truth; docs/architecture/engine-provider-matrix.md mirrors it. | Adding an engine must touch one table; a drifting doc misleads every reader. | tests/integration/engine_matrix_test.mjs |
| R7 | A shipped migration never changes (filename identity + sha256; one transaction per file). | A changed checksum breaks integrity; an edited migration silently diverges deployed DBs. | db/migrations/run.sh |
| R8 | Dispatch fails fast (run.failed) BEFORE spawning when an engine binary or worker image is missing. | Spawning anyway becomes a run that starts, does nothing, and fails confusingly minutes later. | tests/integration/preflight_test.mjs |
| R9 | Container engines run under the §11.2 envelope: read-only rootfs, non-root uid, no-new-privileges, cap-drop, limits. | The envelope is what makes a container cheap to distrust; weakening it silently is a security regression. | tests/integration/container_isolation_test.mjs, tests/integration/no_root_user_test.mjs, tests/integration/readonly_filesystem_test.mjs |
| R10 | A retried container run keeps the same session id; it never silently starts a new conversation. | A retry that changed the session id restarts from zero while looking like a continuation (§15.3). | tests/integration/run_recovery_test.mjs |
| R11 | A restricted profile (readonly) FAILS CLOSED: an engine that cannot enforce the tool policy is refused, never silently run unrestricted. | The CLI is the last line the agent obeys; a proxy can be bypassed, so pushing AllowedTools/DisallowedTools into the engine is the only real guarantee. | tests/integration/tool_policy_test.mjs |
| R12 | A coding engine model id comes from the provider (discovered / verified), never from a hard-coded marketing name. | deepseek-v4.1-flash (marketing) vs deepseek-flash (API id) returns HTTP 400 mid-run; a hard-coded table of names goes stale. | tests/integration/deepseek_discovery_test.mjs |

| R13 | The declarative permission policy (arch 10.5) is wired into the MCP dispatch path: a configured policy must gate every POST /mcp/tools/:name, and every policy module must keep at least one production caller. | The policy shipped with 16 callers, all tests, and gated nothing at runtime (found 2026-09-14); the same declared-but-not-deployed class as the interceptor-matrix lesson. | tests/integration/policy_wired_test.mjs |
| R14 | node-daemon side effects keep single homes: docker lifecycle in container.mjs (plus the R8 docker image inspect in daemon.mjs), engine spawns in executors/ + agent-run.mjs + preflight.mjs, secret env reads in env_allowlist.mjs. | The daemon is the execution trust boundary; a second call site outside these homes silently evades the 11.2 container envelope and the secret scrubber. | tests/lint/no_direct_broker_calls.mjs |
| R15 | Any GitNexus-indexed repo in this workspace keeps zero import cycles; CI re-indexes and fails the build on the first cycle (ci.yml graph-gate job). | One cycle invites the OpenHands frontend pattern (8 cycles across api/, components/, stores/); AEGIS is measured at 0 today and the gate is what keeps that from drifting. | .github/workflows/ci.yml |
## Tham chiếu

- `AEGIS_PLATFORM_ARCHITECTURE.md` giữ các tiết (S3, S6, §8.2, §11.2, §15.3). Trang này là chỉ mục có test cưỡng chế.
- Nguồn của ý tưởng: **Agent Orchestrator** — 10 "load-bearing rules" ngắn, được nêu trong `docs/architecture.md`; bài học AO xem `aegis-agent-orchestrator-learnings.md` §11.
