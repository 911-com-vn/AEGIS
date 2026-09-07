# AEGIS Phase F7 — Proxy / Hook Interceptors Design Supplement

**Date:** 2026-09-07
**Phase:** F7 (ProxyInterceptor + HookInterceptor)
**Status:** Draft for review (brainstorming session 2026-09-07)
**Companion:** [`AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §14
**Main spec:** [`2026-09-06-aegis-implementation-spec.md`](2026-09-06-aegis-implementation-spec.md) §F7

---

## Purpose

This document supplements the main spec §F7 with decisions locked in
brainstorming. The architecture doc §14 is the source of truth for the
interceptor matrix and the §14.1 injection-point rule. This supplement
records **scope for this slice** so F7 can land on a branch independent of
in-progress F3, without waiting for F5/F8.

---

## Locked Decisions

### D1. Slice = modules + CI mocks + one live Claude Code probe

Not the full spec demo ("Profile B + Claude Code on a real task"). That
demo requires F8. This slice:

- Implements `ProxyInterceptor` and `HookInterceptor` as Node modules
- Proves §14.1 (inject at end of last user message, never system prompt)
  with spies in CI
- Runs **one** live `claude` probe when `AEGIS_F7_LIVE=1` (option B)
- Does **not** wire `node-daemon/daemon.mjs` (remains the F1 stub)
- Does **not** run the 100-task `prompt_cache.hit_rate` campaign

### D2. Live engine = Claude Code OAuth via HookInterceptor

Host inventory (2026-09-07): `claude` 2.1.263 with `~/.claude` and no
`ANTHROPIC_API_KEY` → OAuth path. `codex` 0.151.0 is present but is
**proxy-mocked in CI only** this slice.

### D3. Approach = in-process modules (not Docker sidecar, not daemon spawn)

Same shape as F1 interceptor work: files under `node-daemon/interceptors/`,
tests under `node-daemon/test-fixtures/` and `tests/integration/`. The
spec's "HTTP server in container" is honored by binding loopback; the
process that listens is the test (or a future daemon), not a sidecar image.

### D4. Shared injection helper

One function used by both proxy and hook:

```js
appendContext(messages, dossier) → { messages, injected: boolean }
```

Rules (arch §14.1):

- Find the last message with `role === "user"` (string compare,
  case-sensitive, OpenAI/Anthropic both use `"user"`)
- Append `\n\n<aegis-context>${dossier}</aegis-context>` to that
  message's text content
- Never mutate a `role === "system"` message
- If no user message exists: return the input unchanged, `injected: false`

Content shapes handled:

- `content: string` — concatenate
- `content: Array<{type:"text", text:string}|…>` — append to the last
  `type === "text"` part; if none, push a new text part
- Missing/non-string/non-array content: treat as no user text →
  `injected: false`

### D5. TurnEvent contract = F1 `wrapper.mjs` shape

All three strategies emit the same object (arch §14):

```
turn_id, run_id, task_id, workspace_id, engine,
direction: "request" | "response",
messages, files_touched, tokens?, can_inject
```

F7 adds optional `can_block` (boolean) and `error` (string) on the
TurnEvent object. Wrapper keeps `can_inject: false` and does not set
`can_block`. Unknown extra fields remain allowed (N1 / T8 spirit).

### D6. Engine → strategy table

| `engine` id | Strategy | `can_inject` | `can_block` |
|---|---|---|---|
| `claude` | hook | true | false (matrix: limited) |
| `codex`, `qodercli`, `opencode` | proxy (`OPENAI_BASE_URL`) | true | true (hook point only; no approval) |
| `anthropic-apikey` | proxy (`ANTHROPIC_BASE_URL`) | true | true |
| `mock-inline` / default | wrapper | false | false |

`selectInterceptor(engine)` returns `{ strategy, env, hooksPath? }`.
Unknown engine → wrapper.

### D7. CI vs live

- Default `node --test` / `make test`: mocks only. Live file uses
  `test.skip` unless `process.env.AEGIS_F7_LIVE === "1"` and `claude`
  is on `PATH`.
- Missing CLI or unset env → skip, **not** fail.
- Live timeout 60s. Assert process exit 0, hook log contains
  `UserPromptSubmit` and `Stop`, and the submitted user prompt ends
  with `</aegis-context>` without that tag appearing in a system
  message.

### D8. Prompt-cache baseline this slice

Update `docs/baselines/prompt_cache.md` with engine `claude`, sample
size N=1, note **"live probe only — not the F7.2 100-task campaign"**.
The numeric no-regression gate stays F8+.

### D9. Isolation from F3

F7 files live only under `node-daemon/` and `tests/integration/` plus
this spec and the baseline doc. No Go Gateway changes. Work on a
branch/worktree so in-progress F3 audit/OIDC on `main` is untouched.

---

## Components

| Path | Responsibility |
|---|---|
| `node-daemon/interceptors/append_context.mjs` | D4 helper, pure |
| `node-daemon/interceptors/proxy.mjs` | Loopback HTTP reverse proxy; rewrite last user message; emit TurnEvent |
| `node-daemon/interceptors/hook.mjs` | Claude Code hook handlers `UserPromptSubmit` / `Stop` |
| `node-daemon/interceptors/select.mjs` | D6 factory |
| `node-daemon/interceptors/wrapper.mjs` | Unchanged except optional comment pointing at F7 |
| `node-daemon/daemon.mjs` | Unchanged (stub) |
| `docs/baselines/prompt_cache.md` | D8 note |

`proxy.mjs` public API:

```js
startProxy({ listenHost, listenPort, upstream, flavor: "openai"|"anthropic",
             dossier, onEvent, inject = true }) → { url, close() }
```

- `flavor: "openai"`: rewrite `body.messages`
- `flavor: "anthropic"`: rewrite `body.messages`; leave `system` untouched
  (string or array)
- Forward method, path, hop-by-hop-safe headers, and Authorization
- Listen default `127.0.0.1:18080`, path prefix `/proxy`

`hook.mjs` public API:

```js
handleUserPromptSubmit(payload, { dossier }) → prompt string or messages
handleStop(payload, { onEvent }) → void
writeHooksFile(dir, { dossier, onEventPath }) → hooks.json path
```

Claude Code is spawned with `--hooks <path>` (spec §F7.4). The hooks
file points at this module. Exact Claude 2.1 hook JSON schema is
verified against `claude --help` / docs at implementation time; if the
flag name differs, the live test documents the actual flag and the
module adapter stays the only place that knows it.

---

## Data flow

**Proxy (CI mock + future Codex):**

1. Test (or future daemon) calls `startProxy({ dossier, onEvent, upstream })`
2. Fake engine POSTs chat/completions (or messages) to `url`
3. Proxy parses JSON → `appendContext` → forward to `upstream`
4. `onEvent({ kind: "turn_event", event })` with `direction: "request"`
   then again on the upstream response (`direction: "response"`, tokens
   if present)

**Hook (CI mock + live claude):**

1. Claude (or test) invokes `UserPromptSubmit` with the user prompt
2. Handler runs `appendContext` on a one-element user message list
3. Returns the rewritten prompt to Claude
4. On `Stop`, emit `direction: "response"` TurnEvent

**Wrapper:** unchanged JSONL stdout parse from F1.

---

## Error handling

| Case | Behavior |
|---|---|
| Proxy body not JSON / missing `messages` | HTTP 400, do not forward |
| Upstream timeout, reset, or non-2xx transport error | HTTP 502; TurnEvent `direction: "response"` with `error` |
| Listen port in use | `startProxy` rejects; caller fails fast |
| Hook payload missing messages/prompt | Return original input; log; do not throw (N3 fail-open for auxiliary) |
| Hook `Stop` unparseable | Emit minimal TurnEvent (`messages: []`); do not throw |
| `appendContext` finds no user message | `injected: false`; input returned unchanged |
| Live: no `claude` or `AEGIS_F7_LIVE` unset | `test.skip` |

F7 does **not** implement destructive-command blocking. `can_block: true`
on proxy engines is a capability flag only; approval is F5.

---

## Tests

| File | Always in CI | Asserts |
|---|---|---|
| `tests/integration/prompt_cache_invariant_test.mjs` | yes | system unchanged; last user ends with `</aegis-context>`; injecting into system would fail the helper (negative: helper never writes system) |
| `tests/integration/interceptor_matrix_test.mjs` | yes | proxy OpenAI + Anthropic spy rewrite + TurnEvent; hook UserPromptSubmit + Stop; wrapper regression |
| `node-daemon/test-fixtures/proxy_test.mjs` | yes | bind, 400, 502, timeout |
| `node-daemon/test-fixtures/hook_test.mjs` | yes | malformed payload does not throw |
| `tests/integration/live_claude_hook_test.mjs` | no (opt-in) | D7 live probe |

Mock upstream for proxy tests is an in-process `http.createServer` that
echoes the received body so the spy can see the rewritten `messages`.

---

## Out of scope (this slice)

- Wiring interceptors into `daemon.mjs` or Docker `aegis-worker`
- Profile B / worktree / lease (F8)
- Approval / `can_block` enforcement (F5)
- 100-task prompt-cache campaign and Grafana metric emission
- Packs `packs/<engine>.json` (spec §F7.4) — factory table in `select.mjs`
  is enough
- Live Codex / Qoder / OpenCode runs
- Gateway, audit, OIDC (F3)

---

## Acceptance mapped to spec §F7.2

| Criterion | This slice |
|---|---|
| §14.1 injection point | CI invariant test |
| `prompt_cache.hit_rate` no regression ±5% | **Deferred** (D8); probe N=1 only |
| Claude OAuth UserPromptSubmit + Stop | Live probe + hook unit test |
| DeepSeek/Codex/QoderCLI/OpenCode proxy | CI mock OpenAI flavor (one body shape covers all four) |

---

## Task sketch (expanded in the implementation plan)

1. `append_context.mjs` + invariant test
2. `proxy.mjs` + fixture tests + matrix OpenAI/Anthropic rows
3. `hook.mjs` + fixture tests + matrix hook rows
4. `select.mjs` + table tests
5. Live Claude probe (skip by default)
6. Baseline doc note + wrapper comment

---

## Spec self-review

- No TBD/TODO left in requirements; Claude `--hooks` flag is the one
  implementation-time lookup, with a fallback rule (D3/hook API).
- D1 vs spec demo: explicitly narrower; F8 owns the full demo.
- D5 extra fields do not break F1 wrapper parsers (they ignore unknowns).
- Live test cannot fail CI (D7).
- Scope is one plan (interceptor modules), not three phases.
