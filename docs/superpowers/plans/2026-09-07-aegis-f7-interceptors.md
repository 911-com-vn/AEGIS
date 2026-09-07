# AEGIS Phase F7 — Proxy / Hook Interceptors Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ship ProxyInterceptor and HookInterceptor as Node modules that inject `<aegis-context>` at the end of the last user message (never the system prompt), emit F1 `TurnEvent`s, pass CI on mocks, and optionally probe live Claude Code OAuth.

**Architecture:** Pure helper `appendContext` shared by a loopback HTTP reverse proxy (OpenAI/Anthropic JSON bodies) and Claude Code settings-file command hooks (`UserPromptSubmit` / `Stop`). A factory maps `engine` → strategy. `daemon.mjs` stays the F1 stub. Live `claude -p` is opt-in via `AEGIS_F7_LIVE=1`.

**Tech Stack:** Node.js 22+, ESM `.mjs`, `node:http` / `node:test` / `node:assert/strict`. No new npm dependencies. Claude Code 2.1.x for the live probe (`--settings`, not `--hooks`).

**Spec:** [`docs/superpowers/specs/2026-09-07-aegis-f7-interceptors-design.md`](../specs/2026-09-07-aegis-f7-interceptors-design.md) and [`docs/superpowers/specs/2026-09-06-aegis-implementation-spec.md`](../specs/2026-09-06-aegis-implementation-spec.md) §F7.
**Architecture companion:** [`docs/architecture/AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §14.

## Global Constraints

- **Working directory:** repo root. Paths below are relative to it.
- **Isolation (D9):** do this on branch `feat/f7-interceptors` (worktree at execution time). Do **not** stage F3 files (`internal/audit/*`, `cmd/gateway/*`, `internal/router/http_router.go`, etc.). Touch only `node-daemon/`, `tests/integration/*interceptor*`, `tests/integration/live_claude*`, `tests/integration/prompt_cache_invariant*`, `docs/baselines/prompt_cache.md`.
- **Commit cadence:** one conventional commit per task (`feat:`, `test:`, `docs:`).
- **T9:** no org tokens (`super_app`, `911sd`, `sd911`, `crm_orders`, …) under `node-daemon/` or `tests/`.
- **S1:** never pass or write the dangerous-permissions CLI flag in `node-daemon/` or tests (lint greps for it).
- **No network in default tests.** Live test must `skip` unless `AEGIS_F7_LIVE=1` and `claude` is on `PATH`.
- **Node:** ESM `.mjs`, `node --test`.
- **Claude Code 2.1 lock:** there is no `--hooks` flag. Hooks are a `hooks` object inside a settings JSON passed with `--settings <file>`. Command hooks: `{ type: "command", command: "..." }`. `UserPromptSubmit` stdin JSON includes `prompt` (string) and `hook_event_name`. `Stop` stdin JSON includes `hook_event_name`.
- **Injection tag:** `\n\n<aegis-context>${dossier}</aegis-context>` on the last `role === "user"` message only.
- **TurnEvent:** import `newTurnEvent` from `wrapper.mjs`; add optional `can_block` and `error`.

## File map

| Path | Task | Role |
|---|---|---|
| `node-daemon/interceptors/append_context.mjs` | 1 | Pure injection helper |
| `tests/integration/prompt_cache_invariant_test.mjs` | 1 | §14.1 invariant |
| `node-daemon/interceptors/proxy.mjs` | 2 | Loopback reverse proxy |
| `node-daemon/test-fixtures/proxy_test.mjs` | 2 | 400 / 502 / bind |
| `tests/integration/interceptor_matrix_test.mjs` | 2–4 | One row per strategy |
| `node-daemon/interceptors/hook.mjs` | 3 | Submit / Stop handlers + settings writer |
| `node-daemon/interceptors/hook_cli.mjs` | 3 | stdin JSON → handlers (Claude command) |
| `node-daemon/test-fixtures/hook_test.mjs` | 3 | Malformed payload does not throw |
| `node-daemon/interceptors/select.mjs` | 4 | Engine → strategy |
| `tests/integration/live_claude_hook_test.mjs` | 5 | Opt-in live probe |
| `docs/baselines/prompt_cache.md` | 6 | N=1 probe note |
| `node-daemon/interceptors/wrapper.mjs` | 6 | Comment only |
| `node-daemon/daemon.mjs` | — | **Do not modify** |

---

## Task 0: Preflight — branch, Node, leave F3 dirty files alone

**Files:** none

- [ ] **Step 1: Confirm Node 22+**

```bash
node --version
```

Expected: `v22` or newer.

- [ ] **Step 2: Create / enter `feat/f7-interceptors`** (worktree skill at execution). Do not commit unrelated `??` / `M` F3 paths.

- [ ] **Step 3: Baseline daemon unit tests**

```bash
node --test "node-daemon/test-fixtures/*_test.mjs"
```

Expected: pass (wrapper + other F1 fixtures).

- [ ] **Step 4: No commit.**

---

## Task 1: `appendContext` + §14.1 invariant test

**Files:**
- Create: `node-daemon/interceptors/append_context.mjs`
- Test: `tests/integration/prompt_cache_invariant_test.mjs`

**Interfaces:**
- Consumes: nothing
- Produces: `export function appendContext(messages, dossier) → { messages, injected: boolean }`
  - Deep-copies `messages` (never mutates the input array or objects)
  - Last `role === "user"` (exact string) gets the tag on string `content` or last `{type:"text", text}` part
  - No user message, or user content neither string nor array → `{ messages: copy, injected: false }`
  - Never writes `role === "system"`

- [ ] **Step 1: Write the failing test**

File: `tests/integration/prompt_cache_invariant_test.mjs`

```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { appendContext } from '../../node-daemon/interceptors/append_context.mjs';

const TAG_OPEN = '<aegis-context>';
const TAG_CLOSE = '</aegis-context>';

test('appends dossier to last user string content; leaves system untouched', () => {
  const input = [
    { role: 'system', content: 'you are a bot' },
    { role: 'user', content: 'first' },
    { role: 'assistant', content: 'ok' },
    { role: 'user', content: 'second' },
  ];
  const frozenSystem = input[0].content;
  const { messages, injected } = appendContext(input, 'dossier-1');
  assert.equal(injected, true);
  assert.equal(messages[0].content, frozenSystem);
  assert.equal(messages[0].content.includes(TAG_OPEN), false);
  assert.ok(messages[3].content.startsWith('second'));
  assert.ok(messages[3].content.endsWith(TAG_CLOSE));
  assert.ok(messages[3].content.includes(`${TAG_OPEN}dossier-1${TAG_CLOSE}`));
  assert.equal(input[3].content, 'second');
});

test('appends to last text part of array content', () => {
  const { messages, injected } = appendContext([
    { role: 'user', content: [{ type: 'image', url: 'x' }, { type: 'text', text: 'hello' }] },
  ], 'd');
  assert.equal(injected, true);
  const parts = messages[0].content;
  assert.equal(parts[0].url, 'x');
  assert.ok(parts[1].text.endsWith(TAG_CLOSE));
});

test('no user message → injected false, system unchanged', () => {
  const input = [{ role: 'system', content: 'sys' }];
  const { messages, injected } = appendContext(input, 'd');
  assert.equal(injected, false);
  assert.equal(messages[0].content, 'sys');
});
```

- [ ] **Step 2: Run test to verify it fails**

```bash
node --test tests/integration/prompt_cache_invariant_test.mjs
```

Expected: FAIL (module not found or `appendContext` not exported).

- [ ] **Step 3: Write minimal implementation**

File: `node-daemon/interceptors/append_context.mjs`

```js
const SUFFIX = (dossier) => `\n\n<aegis-context>${dossier}</aegis-context>`;

function copyMessages(messages) {
  if (!Array.isArray(messages)) return [];
  return messages.map((m) => {
    if (!m || typeof m !== 'object') return m;
    const out = { ...m };
    if (Array.isArray(m.content)) {
      out.content = m.content.map((p) => (p && typeof p === 'object' ? { ...p } : p));
    }
    return out;
  });
}

function appendToUserContent(content, dossier) {
  const suffix = SUFFIX(dossier);
  if (typeof content === 'string') return { content: content + suffix, ok: true };
  if (!Array.isArray(content)) return { content, ok: false };
  const parts = content.map((p) => (p && typeof p === 'object' ? { ...p } : p));
  for (let i = parts.length - 1; i >= 0; i--) {
    if (parts[i] && parts[i].type === 'text' && typeof parts[i].text === 'string') {
      parts[i].text = parts[i].text + suffix;
      return { content: parts, ok: true };
    }
  }
  parts.push({ type: 'text', text: suffix.trimStart() });
  return { content: parts, ok: true };
}

export function appendContext(messages, dossier) {
  const copy = copyMessages(messages);
  let lastUser = -1;
  for (let i = copy.length - 1; i >= 0; i--) {
    if (copy[i] && copy[i].role === 'user') {
      lastUser = i;
      break;
    }
  }
  if (lastUser < 0) return { messages: copy, injected: false };
  const { content, ok } = appendToUserContent(copy[lastUser].content, dossier);
  if (!ok) return { messages: copy, injected: false };
  copy[lastUser] = { ...copy[lastUser], content };
  return { messages: copy, injected: true };
}
```

- [ ] **Step 4: Run test to verify it passes**

```bash
node --test tests/integration/prompt_cache_invariant_test.mjs
```

Expected: PASS (3 tests).

- [ ] **Step 5: Commit**

```bash
git add node-daemon/interceptors/append_context.mjs tests/integration/prompt_cache_invariant_test.mjs
git commit -m "feat(interceptors): add appendContext helper with §14.1 invariant tests"
```

---

## Task 2: `startProxy` + fixture tests + matrix OpenAI/Anthropic rows

**Files:**
- Create: `node-daemon/interceptors/proxy.mjs`
- Test: `node-daemon/test-fixtures/proxy_test.mjs`
- Test: `tests/integration/interceptor_matrix_test.mjs` (create; proxy rows only)

**Interfaces:**
- Consumes: `appendContext` from Task 1; `newTurnEvent` from `wrapper.mjs`
- Produces: `export async function startProxy(opts) → { url, close }`
  - `opts`: `{ listenHost = "127.0.0.1", listenPort = 18080, upstream, flavor: "openai"|"anthropic", dossier, onEvent, inject = true, runId = "run_test", taskId = "tsk_test", workspaceId = "ws_test", engine = "proxy-test" }`
  - `url` is `http://<host>:<actualPort>/proxy`
  - POST JSON: missing/invalid JSON or missing `messages` → **400**, no upstream
  - Else rewrite `messages` via `appendContext` when `inject` (never rewrite `system`)
  - Emit `onEvent({ kind: "turn_event", event })` request (`can_inject: true`, `can_block: true`) then forward POST body to `upstream` (string URL, e.g. `http://127.0.0.1:PORT/`)
  - Upstream network error → **502** + response TurnEvent with `error` string
  - `close()` stops the server and resolves when listening socket is closed

- [ ] **Step 1: Write the failing tests**

File: `node-daemon/test-fixtures/proxy_test.mjs`

```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { startProxy } from '../interceptors/proxy.mjs';

function listenEcho(handler) {
  return new Promise((resolve) => {
    const s = http.createServer(handler || ((req, res) => {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        res.writeHead(200, { 'content-type': 'application/json' });
        res.end(JSON.stringify({ ok: true, echo: JSON.parse(Buffer.concat(chunks).toString('utf8') || '{}') }));
      });
    }));
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      resolve({ server: s, url: `http://127.0.0.1:${port}/` });
    });
  });
}

function rawPost(url, raw, contentType = 'application/json') {
  return new Promise((resolve, reject) => {
    const u = new URL(url);
    const req = http.request({
      hostname: u.hostname, port: u.port, path: u.pathname + u.search,
      method: 'POST',
      headers: { 'content-type': contentType, 'content-length': Buffer.byteLength(raw) },
    }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => resolve({ status: res.statusCode, body: Buffer.concat(chunks).toString('utf8') }));
    });
    req.on('error', reject);
    req.write(raw);
    req.end();
  });
}

test('400 on non-JSON', async () => {
  const echo = await listenEcho();
  const proxy = await startProxy({ listenPort: 0, upstream: echo.url, flavor: 'openai', dossier: 'd', onEvent() {} });
  try {
    const r = await rawPost(proxy.url, 'not-json');
    assert.equal(r.status, 400);
  } finally {
    await proxy.close();
    echo.server.close();
  }
});

test('400 on JSON without messages', async () => {
  const echo = await listenEcho();
  const proxy = await startProxy({ listenPort: 0, upstream: echo.url, flavor: 'openai', dossier: 'd', onEvent() {} });
  try {
    const r = await rawPost(proxy.url, JSON.stringify({ model: 'x' }));
    assert.equal(r.status, 400);
  } finally {
    await proxy.close();
    echo.server.close();
  }
});

test('502 when upstream is down', async () => {
  const proxy = await startProxy({
    listenPort: 0, upstream: 'http://127.0.0.1:1/', flavor: 'openai', dossier: 'd', onEvent() {},
  });
  try {
    const r = await rawPost(proxy.url, JSON.stringify({ messages: [{ role: 'user', content: 'hi' }] }));
    assert.equal(r.status, 502);
  } finally {
    await proxy.close();
  }
});
```

File: `tests/integration/interceptor_matrix_test.mjs`

```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import http from 'node:http';
import { startProxy } from '../../node-daemon/interceptors/proxy.mjs';

function listenCapture() {
  return new Promise((resolve) => {
    let captured = null;
    const s = http.createServer((req, res) => {
      const chunks = [];
      req.on('data', (c) => chunks.push(c));
      req.on('end', () => {
        captured = JSON.parse(Buffer.concat(chunks).toString('utf8'));
        res.writeHead(200, { 'content-type': 'application/json' });
        res.end(JSON.stringify({ usage: { prompt_tokens: 1, completion_tokens: 1 } }));
      });
    });
    s.listen(0, '127.0.0.1', () => {
      const { port } = s.address();
      resolve({
        server: s,
        url: `http://127.0.0.1:${port}/`,
        getCaptured: () => captured,
      });
    });
  });
}

function postJson(url, obj) {
  return new Promise((resolve, reject) => {
    const raw = JSON.stringify(obj);
    const u = new URL(url);
    const req = http.request({
      hostname: u.hostname, port: u.port, path: u.pathname,
      method: 'POST',
      headers: { 'content-type': 'application/json', 'content-length': Buffer.byteLength(raw) },
    }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => resolve({ status: res.statusCode, body: Buffer.concat(chunks).toString() }));
    });
    req.on('error', reject);
    req.write(raw);
    req.end();
  });
}

async function assertProxyFlavor(t, flavor, body) {
  const up = await listenCapture();
  const events = [];
  const proxy = await startProxy({
    listenPort: 0, upstream: up.url, flavor, dossier: 'live-f7-probe',
    onEvent: (e) => events.push(e), engine: flavor,
  });
  try {
    const r = await postJson(proxy.url, body);
    assert.equal(r.status, 200);
    const cap = up.getCaptured();
    assert.equal(cap.system, body.system);
    const lastUser = [...cap.messages].reverse().find((m) => m.role === 'user');
    assert.ok(String(lastUser.content).endsWith('</aegis-context>'));
    if (cap.messages[0]?.role === 'system') {
      assert.equal(String(cap.messages[0].content).includes('<aegis-context>'), false);
    }
    const reqEv = events.find((e) => e.event?.direction === 'request');
    assert.equal(reqEv.event.can_inject, true);
    assert.equal(reqEv.event.can_block, true);
  } finally {
    await proxy.close();
    up.server.close();
  }
}

test('matrix proxy openai: inject last user, not system', async (t) => {
  await assertProxyFlavor(t, 'openai', {
    system: 'sys',
    messages: [
      { role: 'system', content: 'sys' },
      { role: 'user', content: 'hello' },
    ],
  });
});

test('matrix proxy anthropic: inject last user, leave body.system', async (t) => {
  await assertProxyFlavor(t, 'anthropic', {
    system: 'sys-anthropic',
    messages: [{ role: 'user', content: 'hello' }],
  });
});
```

- [ ] **Step 2: Run tests to verify they fail**

```bash
node --test node-daemon/test-fixtures/proxy_test.mjs tests/integration/interceptor_matrix_test.mjs
```

Expected: FAIL (cannot find `proxy.mjs` / `startProxy`).

- [ ] **Step 3: Write `node-daemon/interceptors/proxy.mjs`**

```js
import http from 'node:http';
import { appendContext } from './append_context.mjs';
import { newTurnEvent } from './wrapper.mjs';

function readBody(req) {
  return new Promise((resolve, reject) => {
    const chunks = [];
    req.on('data', (c) => chunks.push(c));
    req.on('end', () => resolve(Buffer.concat(chunks)));
    req.on('error', reject);
  });
}

function forwardPost(upstream, raw, headers) {
  return new Promise((resolve, reject) => {
    const u = new URL(upstream);
    const req = http.request({
      hostname: u.hostname,
      port: u.port || 80,
      path: u.pathname || '/',
      method: 'POST',
      headers: {
        'content-type': headers['content-type'] || 'application/json',
        'content-length': Buffer.byteLength(raw),
        ...(headers.authorization ? { authorization: headers.authorization } : {}),
      },
    }, (res) => {
      const chunks = [];
      res.on('data', (c) => chunks.push(c));
      res.on('end', () => resolve({
        status: res.statusCode,
        headers: res.headers,
        body: Buffer.concat(chunks),
      }));
    });
    req.on('error', reject);
    req.write(raw);
    req.end();
  });
}

export function startProxy(opts) {
  const listenHost = opts.listenHost ?? '127.0.0.1';
  const listenPort = opts.listenPort ?? 18080;
  const inject = opts.inject !== false;
  const onEvent = opts.onEvent ?? (() => {});
  const meta = {
    runId: opts.runId ?? 'run_test',
    taskId: opts.taskId ?? 'tsk_test',
    workspaceId: opts.workspaceId ?? 'ws_test',
    engine: opts.engine ?? 'proxy-test',
  };

  const server = http.createServer(async (req, res) => {
    try {
      if (req.method !== 'POST') {
        res.writeHead(405);
        res.end();
        return;
      }
      const rawIn = await readBody(req);
      let parsed;
      try {
        parsed = JSON.parse(rawIn.toString('utf8'));
      } catch {
        res.writeHead(400);
        res.end(JSON.stringify({ error: 'invalid json' }));
        return;
      }
      if (!parsed || !Array.isArray(parsed.messages)) {
        res.writeHead(400);
        res.end(JSON.stringify({ error: 'messages required' }));
        return;
      }
      const originalSystem = parsed.system;
      if (inject) {
        const { messages } = appendContext(parsed.messages, opts.dossier ?? '');
        parsed.messages = messages;
      }
      parsed.system = originalSystem;
      const rewritten = Buffer.from(JSON.stringify(parsed));
      const reqEv = newTurnEvent({
        runId: meta.runId, taskId: meta.taskId, workspaceId: meta.workspaceId,
        engine: meta.engine, direction: 'request',
      });
      reqEv.messages = parsed.messages;
      reqEv.can_inject = true;
      reqEv.can_block = true;
      onEvent({ kind: 'turn_event', event: reqEv });
      let up;
      try {
        up = await forwardPost(opts.upstream, rewritten, req.headers);
      } catch (err) {
        const resEv = newTurnEvent({
          runId: meta.runId, taskId: meta.taskId, workspaceId: meta.workspaceId,
          engine: meta.engine, direction: 'response',
        });
        resEv.can_inject = true;
        resEv.can_block = true;
        resEv.error = err.message;
        onEvent({ kind: 'turn_event', event: resEv });
        res.writeHead(502);
        res.end(JSON.stringify({ error: 'upstream' }));
        return;
      }
      const resEv = newTurnEvent({
        runId: meta.runId, taskId: meta.taskId, workspaceId: meta.workspaceId,
        engine: meta.engine, direction: 'response',
      });
      resEv.can_inject = true;
      resEv.can_block = true;
      onEvent({ kind: 'turn_event', event: resEv });
      res.writeHead(up.status, { 'content-type': up.headers['content-type'] || 'application/json' });
      res.end(up.body);
    } catch (err) {
      res.writeHead(500);
      res.end(JSON.stringify({ error: err.message }));
    }
  });

  return new Promise((resolve, reject) => {
    server.once('error', reject);
    server.listen(listenPort, listenHost, () => {
      const addr = server.address();
      resolve({
        url: `http://${listenHost}:${addr.port}/proxy`,
        close: () => new Promise((resClose) => server.close(() => resClose())),
      });
    });
  });
}
```

Note: `newTurnEvent` currently returns `can_inject: false`. Overwrite `can_inject` / `can_block` on the object after creation (as above). Do not change wrapper defaults.

- [ ] **Step 4: Run tests to verify they pass**

```bash
node --test node-daemon/test-fixtures/proxy_test.mjs tests/integration/interceptor_matrix_test.mjs tests/integration/prompt_cache_invariant_test.mjs
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add node-daemon/interceptors/proxy.mjs node-daemon/test-fixtures/proxy_test.mjs tests/integration/interceptor_matrix_test.mjs
git commit -m "feat(interceptors): add loopback ProxyInterceptor with OpenAI/Anthropic rewrite"
```

---

## Task 3: Hook handlers + CLI + matrix hook rows

**Files:**
- Create: `node-daemon/interceptors/hook.mjs`
- Create: `node-daemon/interceptors/hook_cli.mjs`
- Test: `node-daemon/test-fixtures/hook_test.mjs`
- Modify: `tests/integration/interceptor_matrix_test.mjs` (add hook + wrapper rows)

**Interfaces:**
- Consumes: `appendContext`; `newTurnEvent`
- Produces:
  - `handleUserPromptSubmit(payload, { dossier }) → { stdoutJson, messages, injected }`
    - `payload.prompt` string → treat as `[{role:"user", content: prompt}]`
    - `payload.messages` array → use directly
    - Missing both → `injected: false`, `stdoutJson` pass-through `{ continue: true }`, do not throw
    - On inject: `stdoutJson` is
      `{ continue: true, updatedPrompt: <rewritten user text if prompt was string>, hookSpecificOutput: { hookEventName: "UserPromptSubmit", additionalContext: "<aegis-context>…</aegis-context>" } }`
  - `handleStop(payload, { onEvent, runId, taskId, workspaceId, engine }) → void`
    - Always emits a response TurnEvent; unparseable payload → `messages: []`, no throw
  - `writeHooksFile(dir, { dossier, logPath }) → settingsPath`
    - Writes `dir/aegis-hooks-settings.json` with Claude 2.1 `hooks.UserPromptSubmit` / `hooks.Stop` command entries pointing at `hook_cli.mjs` with absolute path
  - `hook_cli.mjs` argv: `user-prompt-submit` | `stop`. Reads stdin JSON, writes a JSONL log line to `AEGIS_HOOK_LOG` (env), prints `stdoutJson` for submit.

- [ ] **Step 1: Write the failing tests**

File: `node-daemon/test-fixtures/hook_test.mjs`

```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { handleUserPromptSubmit, handleStop } from '../interceptors/hook.mjs';

test('malformed submit does not throw', () => {
  const r = handleUserPromptSubmit(null, { dossier: 'd' });
  assert.equal(r.injected, false);
  assert.equal(r.stdoutJson.continue, true);
});

test('malformed stop does not throw', () => {
  const events = [];
  handleStop('nope', { onEvent: (e) => events.push(e) });
  assert.equal(events[0].event.direction, 'response');
  assert.deepEqual(events[0].event.messages, []);
});

test('submit appends to prompt string', () => {
  const r = handleUserPromptSubmit({ prompt: 'hello' }, { dossier: 'x' });
  assert.equal(r.injected, true);
  assert.ok(r.stdoutJson.updatedPrompt.endsWith('</aegis-context>'));
  assert.equal(r.messages[0].role, 'user');
});
```

Append to `tests/integration/interceptor_matrix_test.mjs`:

```js
import { handleUserPromptSubmit, handleStop } from '../../node-daemon/interceptors/hook.mjs';
import { parseTurnEvent } from '../../node-daemon/interceptors/wrapper.mjs';

test('matrix hook UserPromptSubmit + Stop', () => {
  const r = handleUserPromptSubmit({ prompt: 'hello' }, { dossier: 'live-f7-probe' });
  assert.equal(r.injected, true);
  assert.ok(r.messages[0].content.endsWith('</aegis-context>'));
  const events = [];
  handleStop({ hook_event_name: 'Stop' }, { onEvent: (e) => events.push(e), engine: 'claude' });
  assert.equal(events[0].event.direction, 'response');
  assert.equal(events[0].event.can_inject, true);
  assert.equal(events[0].event.can_block, false);
});

test('matrix wrapper still parses JSONL', () => {
  const line = JSON.stringify({
    engine: 'mock-inline', direction: 'response', messages: [], files_touched: [], can_inject: false,
  });
  const ev = parseTurnEvent(line);
  assert.equal(ev.engine, 'mock-inline');
  assert.equal(ev.can_inject, false);
});
```

- [ ] **Step 2: Run tests to verify they fail**

```bash
node --test node-daemon/test-fixtures/hook_test.mjs tests/integration/interceptor_matrix_test.mjs
```

Expected: FAIL on missing `hook.mjs`.

- [ ] **Step 3: Implement `hook.mjs` and `hook_cli.mjs`**

`node-daemon/interceptors/hook.mjs`:

```js
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { appendContext } from './append_context.mjs';
import { newTurnEvent } from './wrapper.mjs';

const TAG = (d) => `<aegis-context>${d}</aegis-context>`;

export function handleUserPromptSubmit(payload, { dossier }) {
  try {
    const p = payload && typeof payload === 'object' ? payload : {};
    let messages;
    if (typeof p.prompt === 'string') {
      messages = [{ role: 'user', content: p.prompt }];
    } else if (Array.isArray(p.messages)) {
      messages = p.messages;
    } else {
      return { stdoutJson: { continue: true }, messages: [], injected: false };
    }
    const { messages: next, injected } = appendContext(messages, dossier ?? '');
    const last = [...next].reverse().find((m) => m.role === 'user');
    const updatedPrompt = typeof last?.content === 'string' ? last.content : undefined;
    return {
      injected,
      messages: next,
      stdoutJson: {
        continue: true,
        ...(updatedPrompt ? { updatedPrompt } : {}),
        hookSpecificOutput: {
          hookEventName: 'UserPromptSubmit',
          additionalContext: injected ? TAG(dossier ?? '') : '',
        },
      },
    };
  } catch {
    return { stdoutJson: { continue: true }, messages: [], injected: false };
  }
}

export function handleStop(payload, opts = {}) {
  const onEvent = opts.onEvent ?? (() => {});
  const ev = newTurnEvent({
    runId: opts.runId ?? 'run_test',
    taskId: opts.taskId ?? 'tsk_test',
    workspaceId: opts.workspaceId ?? 'ws_test',
    engine: opts.engine ?? 'claude',
    direction: 'response',
  });
  ev.can_inject = true;
  ev.can_block = false;
  ev.messages = [];
  try {
    if (payload && typeof payload === 'object' && Array.isArray(payload.messages)) {
      ev.messages = payload.messages;
    }
  } catch {
    ev.messages = [];
  }
  onEvent({ kind: 'turn_event', event: ev });
}

export function writeHooksFile(dir, { logPath } = {}) {
  fs.mkdirSync(dir, { recursive: true });
  const cli = fileURLToPath(new URL('./hook_cli.mjs', import.meta.url));
  const settingsPath = path.join(dir, 'aegis-hooks-settings.json');
  const envPrefix = logPath ? `AEGIS_HOOK_LOG=${JSON.stringify(logPath)} ` : '';
  const settings = {
    hooks: {
      UserPromptSubmit: [{
        hooks: [{ type: 'command', command: `${envPrefix}node ${JSON.stringify(cli)} user-prompt-submit` }],
      }],
      Stop: [{
        hooks: [{ type: 'command', command: `${envPrefix}node ${JSON.stringify(cli)} stop` }],
      }],
    },
  };
  fs.writeFileSync(settingsPath, JSON.stringify(settings, null, 2));
  return settingsPath;
}
```

`node-daemon/interceptors/hook_cli.mjs`:

```js
import fs from 'node:fs';
import { handleUserPromptSubmit, handleStop } from './hook.mjs';

const mode = process.argv[2];
const raw = fs.readFileSync(0, 'utf8');
let payload = {};
try { payload = JSON.parse(raw); } catch { payload = { raw }; }

const logPath = process.env.AEGIS_HOOK_LOG;
function log(obj) {
  if (!logPath) return;
  fs.appendFileSync(logPath, JSON.stringify(obj) + '\n');
}

if (mode === 'user-prompt-submit') {
  const r = handleUserPromptSubmit(payload, { dossier: process.env.AEGIS_DOSSIER || 'live-f7-probe' });
  log({ event: 'UserPromptSubmit', injected: r.injected, updatedPrompt: r.stdoutJson.updatedPrompt });
  process.stdout.write(JSON.stringify(r.stdoutJson));
} else if (mode === 'stop') {
  handleStop(payload, { onEvent: (e) => log({ event: 'Stop', turn: e }) });
  log({ event: 'Stop' });
} else {
  process.stderr.write('usage: hook_cli.mjs user-prompt-submit|stop\n');
  process.exit(2);
}
```

Fix `writeHooksFile` command: do not embed JSON.stringify quotes inside a shell command in a way that breaks. Use:

```js
command: `node ${cli} user-prompt-submit`
```

and set `AEGIS_HOOK_LOG` / `AEGIS_DOSSIER` in the **live test's spawn env**, not inside the command string. Update `writeHooksFile` accordingly (no `envPrefix`).

Correct `writeHooksFile` command entries:

```js
UserPromptSubmit: [{ hooks: [{ type: 'command', command: `node ${cli} user-prompt-submit` }] }],
Stop: [{ hooks: [{ type: 'command', command: `node ${cli} stop` }] }],
```

- [ ] **Step 4: Run tests**

```bash
node --test node-daemon/test-fixtures/hook_test.mjs node-daemon/test-fixtures/proxy_test.mjs tests/integration/interceptor_matrix_test.mjs tests/integration/prompt_cache_invariant_test.mjs
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add node-daemon/interceptors/hook.mjs node-daemon/interceptors/hook_cli.mjs node-daemon/test-fixtures/hook_test.mjs tests/integration/interceptor_matrix_test.mjs
git commit -m "feat(interceptors): add Claude Code HookInterceptor (UserPromptSubmit/Stop)"
```

---

## Task 4: `selectInterceptor` factory

**Files:**
- Create: `node-daemon/interceptors/select.mjs`
- Modify: `tests/integration/interceptor_matrix_test.mjs` (table tests)

**Interfaces:**
- Consumes: nothing from runtime (table only)
- Produces: `export function selectInterceptor(engine) → { strategy, env, flavor?, can_inject, can_block }`
  - `claude` → `{ strategy: "hook", env: {}, can_inject: true, can_block: false }`
  - `codex` | `qodercli` | `opencode` → `{ strategy: "proxy", flavor: "openai", env: { OPENAI_BASE_URL: "http://127.0.0.1:18080/proxy" }, can_inject: true, can_block: true }`
  - `anthropic-apikey` → `{ strategy: "proxy", flavor: "anthropic", env: { ANTHROPIC_BASE_URL: "http://127.0.0.1:18080/proxy" }, can_inject: true, can_block: true }`
  - default / `mock-inline` → `{ strategy: "wrapper", env: {}, can_inject: false, can_block: false }`

- [ ] **Step 1: Write the failing test** (append to matrix file)

```js
import { selectInterceptor } from '../../node-daemon/interceptors/select.mjs';

test('selectInterceptor table', () => {
  assert.equal(selectInterceptor('claude').strategy, 'hook');
  assert.equal(selectInterceptor('claude').can_block, false);
  assert.equal(selectInterceptor('codex').strategy, 'proxy');
  assert.equal(selectInterceptor('codex').flavor, 'openai');
  assert.equal(selectInterceptor('qodercli').flavor, 'openai');
  assert.equal(selectInterceptor('opencode').flavor, 'openai');
  assert.equal(selectInterceptor('anthropic-apikey').flavor, 'anthropic');
  assert.equal(selectInterceptor('mock-inline').strategy, 'wrapper');
  assert.equal(selectInterceptor('unknown-engine').strategy, 'wrapper');
});
```

- [ ] **Step 2: Run to verify fail**

```bash
node --test tests/integration/interceptor_matrix_test.mjs
```

Expected: FAIL (cannot find `select.mjs`).

- [ ] **Step 3: Implement**

`node-daemon/interceptors/select.mjs`:

```js
const PROXY_URL = 'http://127.0.0.1:18080/proxy';

export function selectInterceptor(engine) {
  switch (engine) {
    case 'claude':
      return { strategy: 'hook', env: {}, can_inject: true, can_block: false };
    case 'codex':
    case 'qodercli':
    case 'opencode':
      return {
        strategy: 'proxy', flavor: 'openai',
        env: { OPENAI_BASE_URL: PROXY_URL },
        can_inject: true, can_block: true,
      };
    case 'anthropic-apikey':
      return {
        strategy: 'proxy', flavor: 'anthropic',
        env: { ANTHROPIC_BASE_URL: PROXY_URL },
        can_inject: true, can_block: true,
      };
    default:
      return { strategy: 'wrapper', env: {}, can_inject: false, can_block: false };
  }
}
```

- [ ] **Step 4: Run to verify pass**

```bash
node --test tests/integration/interceptor_matrix_test.mjs
```

Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add node-daemon/interceptors/select.mjs tests/integration/interceptor_matrix_test.mjs
git commit -m "feat(interceptors): add engine-to-strategy factory"
```

---

## Task 5: Opt-in live Claude Code probe

**Files:**
- Create: `tests/integration/live_claude_hook_test.mjs`

**Interfaces:**
- Consumes: `writeHooksFile` from Task 3
- Produces: live test file only

Live spawn (S1: do **not** use the dangerous-permissions flag):

```
claude -p ping --print --output-format json --settings <settingsPath>
```

Env: `AEGIS_HOOK_LOG=<tmp>/hook.jsonl`, `AEGIS_DOSSIER=live-f7-probe`.
Cwd: `t.tmpdir()`. Timeout 60s.
Skip unless `process.env.AEGIS_F7_LIVE === '1'` and `claude` resolves via `command -v` / `which`.

Pass when:
1. exit code 0
2. log file contains a line with `"event":"UserPromptSubmit"` and a line with `"event":"Stop"`
3. `updatedPrompt` on the submit line ends with `</aegis-context>`
4. if JSON stdout from claude includes a `system` string, it must not contain `<aegis-context>`

- [ ] **Step 1: Write the test**

```js
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { writeHooksFile } from '../../node-daemon/interceptors/hook.mjs';

const live = process.env.AEGIS_F7_LIVE === '1';
const hasClaude = spawnSync('which', ['claude'], { encoding: 'utf8' }).status === 0;

test('live claude hook probe', { skip: !live || !hasClaude, timeout: 60_000 }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-f7-'));
  const logPath = path.join(dir, 'hook.jsonl');
  const settingsPath = writeHooksFile(dir, { logPath });
  const child = spawn('claude', ['-p', 'ping', '--print', '--output-format', 'json', '--settings', settingsPath], {
    cwd: dir,
    env: { ...process.env, AEGIS_HOOK_LOG: logPath, AEGIS_DOSSIER: 'live-f7-probe' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let stdout = '';
  child.stdout.setEncoding('utf8');
  child.stdout.on('data', (d) => { stdout += d; });
  const code = await new Promise((resolve, reject) => {
    const t = setTimeout(() => { child.kill('SIGTERM'); reject(new Error('timeout')); }, 60_000);
    child.on('error', reject);
    child.on('close', (c) => { clearTimeout(t); resolve(c); });
  });
  assert.equal(code, 0);
  const log = fs.readFileSync(logPath, 'utf8');
  assert.ok(log.includes('"event":"UserPromptSubmit"'));
  assert.ok(log.includes('"event":"Stop"'));
  const submit = log.split('\n').map((l) => { try { return JSON.parse(l); } catch { return null; } }).find((o) => o?.event === 'UserPromptSubmit');
  assert.ok(submit.updatedPrompt.endsWith('</aegis-context>'));
  assert.equal(stdout.includes('<aegis-context>') && /"system"\s*:\s*"[^"]*<aegis-context>/.test(stdout), false);
});
```

- [ ] **Step 2: Default CI run (must skip, not fail)**

```bash
node --test tests/integration/live_claude_hook_test.mjs
```

Expected: skip (or pass-with-skip). Exit 0.

- [ ] **Step 3: No extra implementation** unless skip logic is wrong.

- [ ] **Step 4: Commit**

```bash
git add tests/integration/live_claude_hook_test.mjs
git commit -m "test(interceptors): add opt-in live Claude Code hook probe"
```

- [ ] **Step 5 (human machine, not CI):** `AEGIS_F7_LIVE=1 node --test tests/integration/live_claude_hook_test.mjs` — if Claude 2.1 ignores `updatedPrompt`, keep the log-file assertions and document the observed stdout in the task report; do not fail CI.

---

## Task 6: Baseline doc + wrapper pointer

**Files:**
- Modify: `docs/baselines/prompt_cache.md`
- Modify: `node-daemon/interceptors/wrapper.mjs` (comment only, lines 7–8)

- [ ] **Step 1: Replace the TBD table in `docs/baselines/prompt_cache.md`**

```markdown
## Current measurement

F7 slice (2026-09-07): live probe only — **N=1, not the F7.2 100-task campaign**.
Numeric no-regression gate stays F8+.

| Engine | Cache hit rate | Sample size | Date |
|---|---|---|---|
| claude (OAuth / HookInterceptor) | not measured (probe N=1) | 1 | 2026-09-07 |
```

- [ ] **Step 2: Change wrapper comment** from “Proxy and Hook come in F7” to “Proxy: `proxy.mjs`. Hook: `hook.mjs`. Factory: `select.mjs`.”

- [ ] **Step 3: `make lint-no-org-names` and**

```bash
node --test "node-daemon/test-fixtures/*_test.mjs"
node --test "tests/integration/*_test.mjs"
```

Expected: T9 OK; all node tests pass; live file skipped.

- [ ] **Step 4: Commit**

```bash
git add docs/baselines/prompt_cache.md node-daemon/interceptors/wrapper.mjs
git commit -m "docs(interceptors): record F7 live-probe baseline and wrapper pointers"
```

---

## Spec coverage (self-review)

| Spec item | Task |
|---|---|
| D4 `appendContext` + §14.1 | 1 |
| D3/D5 proxy + TurnEvent + 400/502 | 2 |
| D2/D6 hook + `--settings` + UserPromptSubmit/Stop | 3 |
| D6 factory table | 4 |
| D7 live skip + probe | 5 |
| D8 baseline note | 6 |
| D1/D9 no daemon.mjs / no F3 | Global + Task 0 |
| Spec `--hooks` vs Claude 2.1 `--settings` | Task 3 + Global Constraints (locked to `--settings`) |
| `can_block` enforcement / F8 demo / 100-task cache | Out of scope (spec) |
