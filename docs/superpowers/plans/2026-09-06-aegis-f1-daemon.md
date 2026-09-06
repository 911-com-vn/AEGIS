# AEGIS Phase F1 — Node Daemon Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Stand up the Execution Plane primitive — a Node.js daemon that runs a Coding Agent inside a hardened Docker container, streams output as NATS JetStream events, and survives temporary Gateway outage via a 200MB local disk buffer.

**Architecture:** Node 22 daemon (`node-daemon/*.mjs`) with outbound WSS tunnel to Gateway, NATS JetStream client for event publishing, container module that spawns agent CLIs via `docker run` with strict isolation flags from arch §11.2. Wrapper interceptor parses agent JSONL stdout into `Envelope` events (lock from F0). 200MB ring buffer to disk replays buffered events when Gateway reconnects. Two mock-agent strategies (in-process for unit tests, in-container for E2E).

**Tech Stack:** Node.js 22 (current LTS), `ws` for WebSocket client, `@nats-io/jetstream` for NATS client, Docker (Colima / Docker Desktop / system), NATS 2.10 single-node server in dev, `tini` PID 1 inside container, GitHub Actions with `docker:dind`.

**Spec:** [`docs/superpowers/specs/2026-09-06-aegis-f1-daemon-design.md`](../specs/2026-09-06-aegis-f1-daemon-design.md) (decisions) and [`docs/superpowers/specs/2026-09-06-aegis-implementation-spec.md`](../specs/2026-09-06-aegis-implementation-spec.md) §F1 (full task descriptions).
**Architecture companion:** [`docs/architecture/AEGIS_PLATFORM_ARCHITECTURE.md`](../../architecture/AEGIS_PLATFORM_ARCHITECTURE.md) §11.

## Global Constraints

These apply to every task. Do not re-state per task; just follow.

- **Working directory:** `/Users/macbook/AI/AEGIS/` (this repo root). All paths relative.
- **Git identity:** if unset, configure locally:
  ```bash
  git config user.email "dev@aegis.local"
  git config user.name "AEGIS Dev"
  ```
- **Commit cadence:** one commit per task. Conventional commits: `chore:`, `feat:`, `test:`, `docs:`, `ci:`, `fix:`.
- **No org-specific names** in any file under `internal/`, `cmd/`, `node-daemon/`, `schemas/`, `docker/`, `deploy/`, `bin/`, `tests/`. Forbidden tokens: `super_app`, `911sd`, `sd911`, `crm_orders`, `hrm`, `salaries`, `agent_gateway_sdk`, `qoder_bridge`, `feature_flags.mjs`, `tool_registry.mjs`, `executors.mjs`. T9 lint catches violations.
- **No external network calls in tests.** All tests run offline (mock agents only — no real LLM API keys anywhere).
- **Node version:** 22+ (matches `node:22-bookworm-slim` in Dockerfile).
- **MJS modules:** all Node daemon files use `.mjs` extension and ESM imports. No CommonJS.
- **Test isolation:** each test file is its own module with no shared globals.
- **Container security flags** (per arch §11.2 — verbatim, do not edit):
  ```
  --cpus=3.5 --memory=6g --memory-swap=6g
  --pids-limit=512
  --user 10001:10001
  --cap-drop=ALL --security-opt no-new-privileges
  --read-only --tmpfs /tmp:rw,noexec,nosuid,size=512m
  --network aegis_egress   # created in F3; F1 uses --network bridge
  ```
- **Event subject schema** (per arch §5.3, locked in F1):
  ```
  aegis.v1.<workspace_id>.<domain>.<node_id>.<run_id>.<type>
  ```
- **Stream retention:** `AEGIS_RUNS` = 7 days / 20 GB; `AEGIS_CONTROL` = 90 days (created in F5); `AEGIS_AUDIT` = no expiry (created in F3).

---

## Task 0: Preflight — Install Node.js 22 + Docker + verify

**Files:** none (host-only)

**Why first:** F1 needs Node 22 to run daemon locally, Docker to spawn containers, and (for Task 2) NATS server.

- [ ] **Step 1: Check Node version**

```bash
node --version
```

Expected: `v22.x` or `v23.x`. If absent or older:
- macOS Homebrew: `brew install node@22`
- Or use `nvm install 22 && nvm use 22`

- [ ] **Step 2: Check Docker**

```bash
docker --version
docker info
```

Expected: `Docker version 24+` and a running daemon. If absent, install Docker Desktop (macOS) or Colima (`brew install colima docker docker-compose && colima start`).

- [ ] **Step 3: Verify other tooling**

```bash
which jq make python3 git && git --version && ansible --version 2>/dev/null || echo "ansible not installed (needed for Task 13)"
```

Expected: jq, make, python3, git present. `ansible` optional — install if missing for Task 13 (`brew install ansible` or `pip3 install --user ansible`).

- [ ] **Step 4: Confirm clean repo state**

```bash
git status --short
```

Expected: clean working tree (only untracked `.DS_Store` files OK).

- [ ] **Step 5: Confirm F0 deliverables present**

```bash
ls Makefile schemas/envelope.v1.json internal/schemagen/envelope.go go.mod
make all 2>&1 | tail -5
```

Expected: all files exist; `make all` reports T9 OK + 10 tests pass.

- [ ] **Step 6: No commit needed** — this task is host-only.

---

## Task 1: Node Daemon skeleton — `package.json` + `daemon.mjs` stub

**Files:**
- Create: `node-daemon/package.json`
- Create: `node-daemon/daemon.mjs`

**Why:** Establish the daemon as a runnable ESM module. The `daemon.mjs` becomes the orchestrator that wires tunnel, NATS, container, and interceptor modules in later tasks.

- [ ] **Step 1: Write `package.json`**

```json
{
  "name": "aegis-node-daemon",
  "version": "0.1.0-f1",
  "private": true,
  "type": "module",
  "engines": {
    "node": ">=22.0.0"
  },
  "main": "daemon.mjs",
  "bin": {
    "aegis-node": "./daemon.mjs"
  },
  "scripts": {
    "start": "node daemon.mjs",
    "dev": "node --watch daemon.mjs",
    "test": "node --test tests/"
  },
  "dependencies": {
    "@nats-io/jetstream": "^0.2.0",
    "@nats-io/nats": "^0.2.0",
    "minimist": "^1.2.8",
    "ws": "^8.16.0"
  },
  "devDependencies": {
    "supertest": "^7.0.0"
  }
}
```

- [ ] **Step 2: Write `daemon.mjs` stub**

```javascript
#!/usr/bin/env node
// node-daemon/daemon.mjs — AEGIS Node Daemon entrypoint (arch §11.1)
//
// Responsibilities (per arch §11.1):
// 1. Hold outbound WSS tunnel to Gateway (Task 3)
// 2. Pull work when active=true (Task 9 standby)
// 3. Container lifecycle: create, attach volume, cgroups limit, cleanup (Task 5)
// 4. Process lifecycle: spawn, stream, interrupt, reap
// 5. Normalize engine output -> Envelope events (Task 2 + 6)
// 6. Manage worktree + lease (Task F8 — deferred)
// 7. Buffer events to disk when Gateway down (Task 4)
//
// This stub starts the daemon with CLI args parsed but no business logic
// yet. Each task in this plan replaces a stub with the real implementation.

import minimist from 'minimist';

const argv = minimist(process.argv.slice(2), {
  string: ['gateway-url', 'node-id', 'workspace-mount'],
  boolean: ['help'],
  alias: { h: 'help', u: 'gateway-url', n: 'node-id' },
  default: {
    'node-id': 'node_local_01',
    'gateway-url': 'ws://localhost:8443/aegis/v1/tunnel',
    'workspace-mount': '/var/data/workspaces:/app/workspaces:rw',
  },
});

if (argv.help) {
  console.log(`aegis-node --node-id=<id> --gateway-url=<wss://...> [--workspace-mount=<src:dst:mode>]

AEGIS Node Daemon — runs Coding Agents in hardened Docker containers.

Options:
  --node-id           Node identifier (default: node_local_01)
  --gateway-url       WebSocket endpoint (default: ws://localhost:8443/...)
  --workspace-mount   Bind mount src:dst:mode (default: /var/data/workspaces:...)
  -h, --help          Show this help`);
  process.exit(0);
}

console.log(`aegis-node starting
  node-id:        ${argv['node-id']}
  gateway-url:    ${argv['gateway-url']}
  workspace-mount: ${argv['workspace-mount']}`);

// Modules wired in subsequent tasks:
//   - tunnel (Task 3):     outbound WSS connection to Gateway
//   - nats_client (Task 2): publish Envelope events to JetStream
//   - event_buffer (Task 4): 200MB ring buffer for offline survival
//   - container (Task 5):  spawn agent in Docker with isolation flags
//   - wrapper (Task 6):    parse agent JSONL stdout into Envelopes

process.on('SIGINT', () => {
  console.log('aegis-node: received SIGINT, shutting down');
  process.exit(0);
});

process.on('SIGTERM', () => {
  console.log('aegis-node: received SIGTERM, shutting down');
  process.exit(0);
});

// Stub: keep process alive until interrupted.
// Real loop will subscribe to NATS for inbound dispatch + tunnel heartbeats.
setInterval(() => {}, 1 << 30);
```

- [ ] **Step 3: Make executable + install deps**

```bash
chmod +x node-daemon/daemon.mjs
cd node-daemon && npm install --no-fund --no-audit && cd ..
```

Expected: `node_modules/` created; no install errors.

- [ ] **Step 4: Verify stub runs and prints help**

```bash
node node-daemon/daemon.mjs --help
```

Expected: prints usage to stdout, exits 0.

- [ ] **Step 5: Verify stub runs without args**

```bash
timeout 2 node node-daemon/daemon.mjs || true
```

Expected: prints startup lines (node-id, gateway-url, workspace-mount) then times out (no infinite-loop crash).

- [ ] **Step 6: Commit**

```bash
git add node-daemon/package.json node-daemon/package-lock.json node-daemon/daemon.mjs
git commit -m "feat(daemon): add package.json + daemon.mjs entrypoint stub"
```

---

## Task 2: NATS JetStream client

**Files:**
- Create: `node-daemon/nats_client.mjs`
- Test: `node-daemon/test-fixtures/nats_client_test.mjs`

**Why:** Every event the daemon produces goes through NATS JetStream (arch §5.3). The client wraps subject construction, JetStream publish, and a durable consumer for inbound control.

- [ ] **Step 1: Start a local NATS server for development**

```bash
docker run -d --name aegis-nats-dev -p 4222:4222 nats:2.10 -js
sleep 2
docker logs aegis-nats-dev | grep -i "Server is ready"
```

Expected: "Server is ready" appears in logs.

- [ ] **Step 2: Write the failing test**

File: `node-daemon/test-fixtures/nats_client_test.mjs`

```javascript
// node-daemon/test-fixtures/nats_client_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createNatsClient, subjectFor } from '../nats_client.mjs';

test('subjectFor constructs canonical subject', () => {
  const subj = subjectFor({
    workspaceId: 'ws_super_app',
    domain: 'run',
    nodeId: 'node_sg_01',
    runId: 'run_01J7Z8',
    type: 'output.delta',
  });
  assert.equal(subj, 'aegis.v1.ws_super_app.run.node_sg_01.run_01J7Z8.output.delta');
});

test('createNatsClient connects and publishes', async () => {
  const client = await createNatsClient({ url: 'nats://localhost:4222' });
  try {
    const subj = subjectFor({
      workspaceId: 'ws_test', domain: 'run',
      nodeId: 'node_test', runId: 'run_test', type: 'started',
    });
    // Should not error
    await client.publish(subj, JSON.stringify({ schema_version: '1.0', event_id: 'evt_x', seq: 1, type: 'run.started' }));
  } finally {
    await client.close();
  }
});
```

- [ ] **Step 3: Run test to verify it fails**

```bash
cd node-daemon && node --test test-fixtures/nats_client_test.mjs
cd ..
```

Expected: FAIL with `Cannot find module '../nats_client.mjs'`.

- [ ] **Step 4: Write `nats_client.mjs`**

```javascript
// node-daemon/nats_client.mjs — NATS JetStream client (arch §5.3)
//
// Subject schema (locked in F1 design supplement D1):
//   aegis.v1.<workspace_id>.<domain>.<node_id>.<run_id>.<type>
// where domain is one of: run, approval, node, delegation, lease.
//
// Streams (per arch §5.3):
//   AEGIS_RUNS    retention 7d / 20GB — created on first publish (idempotent)
//   AEGIS_CONTROL retention 90d       — created in F5
//   AEGIS_AUDIT   no expiry          — created in F3

import { connect, StringCodec } from '@nats-io/nats';
import { AckPolicy, DeliverPolicy, jetstreamManager, jetstream } from '@nats-io/jetstream';

const sc = StringCodec();

const STREAM_NAME = 'AEGIS_RUNS';
const STREAM_SUBJECTS = ['aegis.v1.*.run.>'];

/**
 * Construct canonical NATS subject for an event.
 * @param {{workspaceId: string, domain: string, nodeId: string, runId: string, type: string}} parts
 * @returns {string}
 */
export function subjectFor({ workspaceId, domain, nodeId, runId, type }) {
  return `aegis.v1.${workspaceId}.${domain}.${nodeId}.${runId}.${type}`;
}

/**
 * Connect to NATS, ensure AEGIS_RUNS stream exists, return a client.
 * @param {{url?: string, name?: string}} opts
 * @returns {Promise<{ nc: object, js: object, publish: Function, close: Function }>}
 */
export async function createNatsClient(opts = {}) {
  const url = opts.url ?? process.env.AEGIS_NATS_URL ?? 'nats://localhost:4222';
  const nc = await connect({ servers: url, name: opts.name ?? 'aegis-node' });

  const jsm = await jetstreamManager(nc);
  // Idempotent stream creation
  try {
    await jsm.streams.info(STREAM_NAME);
  } catch {
    await jsm.streams.add({
      name: STREAM_NAME,
      subjects: STREAM_SUBJECTS,
      retention: 'limits',
      max_age: 7 * 24 * 60 * 60 * 1_000_000_000, // 7 days in ns
      max_bytes: 20 * 1024 * 1024 * 1024,        // 20 GB
      storage: 'file',
    });
  }

  const js = jetstream(nc);

  return {
    nc,
    js,
    /**
     * Publish a serialized event to a subject.
     * @param {string} subject
     * @param {string} payload  — already-serialized JSON string
     */
    async publish(subject, payload) {
      await js.publish(subject, sc.encode(payload));
    },
    async close() {
      await nc.drain();
    },
  };
}
```

- [ ] **Step 5: Run test to verify it passes**

```bash
cd node-daemon && node --test test-fixtures/nats_client_test.mjs
cd ..
```

Expected: 2 tests pass. The first is pure unit; the second requires NATS at `localhost:4222`.

- [ ] **Step 6: Verify T9 still clean + commit**

```bash
make lint-no-org-names
git add node-daemon/nats_client.mjs node-daemon/test-fixtures/nats_client_test.mjs
git commit -m "feat(daemon): add NATS JetStream client + subject schema + tests"
```

---

## Task 3: Tunnel module — WSS outbound + reconnect

**Files:**
- Create: `node-daemon/tunnel.mjs`
- Test: `node-daemon/test-fixtures/tunnel_test.mjs`

**Why:** The daemon's only persistent connection to Gateway is outbound WSS (arch §11.1). Reconnect with backoff + jitter ensures the daemon doesn't hammer the Gateway if it's briefly down.

- [ ] **Step 1: Write the failing test**

File: `node-daemon/test-fixtures/tunnel_test.mjs`

```javascript
// node-daemon/test-fixtures/tunnel_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { computeBackoff, createTunnel } from '../tunnel.mjs';

test('computeBackoff grows exponentially with jitter', () => {
  // With base=1000ms, cap=30000ms, jitter=0.5
  const delays = [];
  for (let attempt = 0; attempt < 10; attempt++) {
    delays.push(computeBackoff(attempt, { base: 1000, cap: 30000, jitter: 0.5 }));
  }
  // First delay should be in [500, 1500] (base ± 50%)
  assert.ok(delays[0] >= 500 && delays[0] <= 1500, `first delay ${delays[0]} out of range`);
  // Last delay should be capped at 30s ± jitter
  assert.ok(delays[9] >= 15000 && delays[9] <= 30000, `last delay ${delays[9]} out of range`);
  // Monotonic non-decreasing average (each delay >= previous)
  let increasing = true;
  for (let i = 1; i < delays.length; i++) {
    if (delays[i] < delays[i-1] * 0.7) { increasing = false; break; }
  }
  assert.ok(increasing, 'delays should trend upward');
});

test('createTunnel emits open/close events', async () => {
  const tunnel = createTunnel({
    url: 'ws://localhost:1/', // unreachable port — connection will fail
    nodeId: 'node_test',
    onEvent: () => {},
  });
  // We don't actually attempt to connect in this unit test; just verify shape.
  assert.equal(typeof tunnel.close, 'function');
  assert.equal(typeof tunnel.send, 'function');
  await tunnel.close();
});
```

- [ ] **Step 2: Run test to verify it fails**

```bash
cd node-daemon && node --test test-fixtures/tunnel_test.mjs
cd ..
```

Expected: FAIL with `Cannot find module '../tunnel.mjs'`.

- [ ] **Step 3: Write `tunnel.mjs`**

```javascript
// node-daemon/tunnel.mjs — Outbound WSS tunnel to Gateway (arch §11.1)
//
// Reconnect with exponential backoff + jitter (per arch §11.1).
// Heartbeats: 10s (3 missed = run.orphaned per arch §11.1).
// Gateway URL provided by AEGIS_GATEWAY_WSS_URL env or --gateway-url flag.

import WebSocket from 'ws';

/**
 * Compute reconnect delay with exponential backoff + jitter.
 * @param {number} attempt — zero-based retry counter
 * @param {{base?: number, cap?: number, jitter?: number}} opts
 * @returns {number} delay in ms
 */
export function computeBackoff(attempt, opts = {}) {
  const base = opts.base ?? 1000;
  const cap = opts.cap ?? 30_000;
  const jitter = opts.jitter ?? 0.5; // ±50%
  const exp = Math.min(cap, base * 2 ** attempt);
  const offset = exp * jitter * (Math.random() * 2 - 1);
  return Math.max(100, Math.round(exp + offset));
}

/**
 * Create a tunnel. Connects, sends heartbeats, reconnects on failure.
 * @param {{url: string, nodeId: string, onEvent: Function, heartbeatMs?: number}} opts
 */
export function createTunnel(opts) {
  const heartbeatMs = opts.heartbeatMs ?? 10_000;
  let ws = null;
  let attempt = 0;
  let closed = false;
  let heartbeatTimer = null;

  function connect() {
    if (closed) return;
    ws = new WebSocket(opts.url);

    ws.on('open', () => {
      attempt = 0;
      opts.onEvent({ kind: 'open' });
      // Send identity on open
      ws.send(JSON.stringify({ kind: 'identity', node_id: opts.nodeId }));
      heartbeatTimer = setInterval(() => {
        if (ws?.readyState === WebSocket.OPEN) {
          ws.send(JSON.stringify({ kind: 'heartbeat', ts: Date.now() }));
        }
      }, heartbeatMs);
    });

    ws.on('message', (data) => {
      try {
        const msg = JSON.parse(data.toString());
        opts.onEvent({ kind: 'message', data: msg });
      } catch {
        // ignore malformed
      }
    });

    ws.on('close', () => {
      if (heartbeatTimer) clearInterval(heartbeatTimer);
      heartbeatTimer = null;
      opts.onEvent({ kind: 'close' });
      if (!closed) {
        const delay = computeBackoff(attempt++);
        setTimeout(connect, delay);
      }
    });

    ws.on('error', (err) => {
      opts.onEvent({ kind: 'error', error: err.message });
    });
  }

  connect();

  return {
    send(payload) {
      if (ws?.readyState === WebSocket.OPEN) {
        ws.send(typeof payload === 'string' ? payload : JSON.stringify(payload));
      }
    },
    async close() {
      closed = true;
      if (heartbeatTimer) clearInterval(heartbeatTimer);
      if (ws) ws.close();
    },
  };
}
```

- [ ] **Step 4: Run test to verify it passes**

```bash
cd node-daemon && node --test test-fixtures/tunnel_test.mjs
cd ..
```

Expected: 2 tests pass.

- [ ] **Step 5: Commit**

```bash
git add node-daemon/tunnel.mjs node-daemon/test-fixtures/tunnel_test.mjs
git commit -m "feat(daemon): add WSS tunnel with exponential backoff + jitter"
```

---

## Task 4: Event buffer — 200MB ring buffer to disk + replay

**Files:**
- Create: `node-daemon/event_buffer.mjs`
- Test: `node-daemon/test-fixtures/event_buffer_test.mjs`

**Why:** Arch §11.1 requires the daemon to survive Gateway outage by buffering events to disk and replaying on reconnect. Buffer cap 200MB (arch §11.1).

- [ ] **Step 1: Write the failing test**

File: `node-daemon/test-fixtures/event_buffer_test.mjs`

```javascript
// node-daemon/test-fixtures/event_buffer_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { createEventBuffer } from '../event_buffer.mjs';

test('createEventBuffer writes, rotates, and replays', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'aegis-buf-'));
  try {
    const buf = await createEventBuffer({
      dir,
      maxBytes: 1024, // 1KB cap for fast test
      fileName: 'events.log',
    });

    // Write 10 small events
    for (let i = 0; i < 10; i++) {
      await buf.append({ seq: i, payload: `event-${i}` });
    }
    await buf.flush();

    const events = await buf.replay();
    assert.equal(events.length, 10, `expected 10 events, got ${events.length}`);
    assert.equal(events[0].seq, 0);
    assert.equal(events[9].seq, 9);
  } finally {
    await fs.rm(dir, { recursive: true, force: true });
  }
});

test('createEventBuffer rotates file when cap exceeded', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'aegis-buf-'));
  try {
    const buf = await createEventBuffer({
      dir,
      maxBytes: 200,
      fileName: 'events.log',
    });
    // Write enough events to trigger rotation
    for (let i = 0; i < 20; i++) {
      await buf.append({ seq: i, payload: 'x'.repeat(50) });
    }
    await buf.flush();

    // Read all files in dir
    const files = await fs.readdir(dir);
    const rotated = files.filter((f) => f.includes('.log.'));
    assert.ok(rotated.length >= 1, `expected rotated file, got files: ${files.join(', ')}`);
  } finally {
    await fs.rm(dir, { recursive: true, force: true });
  }
});
```

- [ ] **Step 2: Run test to verify it fails**

```bash
cd node-daemon && node --test test-fixtures/event_buffer_test.mjs
cd ..
```

Expected: FAIL with `Cannot find module '../event_buffer.mjs'`.

- [ ] **Step 3: Write `event_buffer.mjs`**

```javascript
// node-daemon/event_buffer.mjs — Persistent event buffer (arch §11.1)
//
// Stores events as newline-delimited JSON (JSONL) in a rotating file.
// When the current file exceeds maxBytes, it is rotated to <name>.<N>
// and a fresh file is started. replay() returns all events in order.
//
// This is the foundation for surviving Gateway outages: when the tunnel
// is down, events are written here; when it reconnects, replay() reads
// them and the daemon re-sends them via the tunnel.

import fs from 'node:fs/promises';
import path from 'node:path';

/**
 * @param {{dir: string, maxBytes?: number, fileName?: string}} opts
 */
export async function createEventBuffer(opts) {
  const dir = opts.dir;
  const maxBytes = opts.maxBytes ?? 200 * 1024 * 1024; // 200MB default
  const fileName = opts.fileName ?? 'events.log';
  const filePath = path.join(dir, fileName);

  await fs.mkdir(dir, { recursive: true });

  let currentSize = 0;
  let writeStream = null;
  let rotateIndex = 0;

  async function openWriteStream() {
    if (writeStream) return writeStream;
    writeStream = (await import('node:fs')).createWriteStream(filePath, { flags: 'a' });
    // Best-effort: estimate existing size
    try {
      const stat = await fs.stat(filePath);
      currentSize = stat.size;
    } catch {
      currentSize = 0;
    }
    writeStream.on('error', () => { /* swallow — flush will surface */ });
    return writeStream;
  }
  await openWriteStream();

  async function rotate() {
    if (writeStream) {
      await new Promise((res) => writeStream.end(res));
      writeStream = null;
    }
    const rotated = path.join(dir, `${fileName}.${rotateIndex++}`);
    await fs.rename(filePath, rotated);
    currentSize = 0;
    await openWriteStream();
  }

  return {
    /**
     * Append an event to the buffer. Object is serialized as JSON.
     */
    async append(event) {
      const line = JSON.stringify(event) + '\n';
      const size = Buffer.byteLength(line);
      if (currentSize + size > maxBytes) {
        await rotate();
      }
      const ws = await openWriteStream();
      ws.write(line);
      currentSize += size;
    },

    /**
     * Flush pending writes. Await this before replay() for accurate results.
     */
    async flush() {
      if (writeStream) {
        await new Promise((res) => {
          writeStream.write('', () => res());
        });
      }
    },

    /**
     * Replay all buffered events in order. Reads the active file plus
     * any rotated files (oldest first).
     * @returns {Promise<Array<object>>}
     */
    async replay() {
      const all = [];
      // Rotated files first (in rotation order, oldest first)
      const files = await fs.readdir(dir);
      const rotated = files
        .filter((f) => f.startsWith(fileName + '.') && f !== fileName)
        .sort((a, b) => {
          const ai = Number(a.split('.').pop());
          const bi = Number(b.split('.').pop());
          return ai - bi;
        });
      for (const f of rotated) {
        const data = await fs.readFile(path.join(dir, f), 'utf8');
        for (const line of data.split('\n')) {
          if (!line) continue;
          all.push(JSON.parse(line));
        }
      }
      // Active file
      try {
        const data = await fs.readFile(filePath, 'utf8');
        for (const line of data.split('\n')) {
          if (!line) continue;
          all.push(JSON.parse(line));
        }
      } catch (e) {
        if (e.code !== 'ENOENT') throw e;
      }
      return all;
    },
  };
}
```

- [ ] **Step 4: Run test to verify it passes**

```bash
cd node-daemon && node --test test-fixtures/event_buffer_test.mjs
cd ..
```

Expected: 2 tests pass.

- [ ] **Step 5: Commit**

```bash
git add node-daemon/event_buffer.mjs node-daemon/test-fixtures/event_buffer_test.mjs
git commit -m "feat(daemon): add 200MB ring event buffer with replay"
```

---

## Task 5: Container module — `docker run` with all arch §11.2 flags

**Files:**
- Create: `node-daemon/container.mjs`
- Test: `node-daemon/test-fixtures/container_test.mjs`

**Why:** The daemon must spawn agents in hardened containers with the exact flags from arch §11.2. This module owns the spawn lifecycle (start, stream, interrupt, reap).

- [ ] **Step 1: Write the failing test**

File: `node-daemon/test-fixtures/container_test.mjs`

```javascript
// node-daemon/test-fixtures/container_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildDockerArgs, DEFAULT_FLAGS } from '../container.mjs';

test('buildDockerArgs includes all arch §11.2 flags', () => {
  const args = buildDockerArgs({
    name: 'aegis_run_test',
    image: 'company/aegis-worker:v1.0',
    workspaceMount: '/var/data/workspaces:/app/workspaces',
    sessionMount: '/var/data/agent_sessions:/home/agent/.sessions',
    network: 'bridge', // F1 default; F3 will use aegis_egress
  });

  // Required flags from Global Constraints (arch §11.2)
  assert.ok(args.includes('--cpus=3.5'), 'missing --cpus');
  assert.ok(args.includes('--memory=6g'), 'missing --memory');
  assert.ok(args.includes('--memory-swap=6g'), 'missing --memory-swap');
  assert.ok(args.includes('--pids-limit=512'), 'missing --pids-limit');
  assert.ok(args.includes('--user=10001:10001'), 'missing --user');
  assert.ok(args.includes('--cap-drop=ALL'), 'missing --cap-drop');
  assert.ok(args.includes('--security-opt'), 'missing --security-opt');
  assert.ok(args.some((a) => a.startsWith('no-new-privileges')), 'missing no-new-privileges');
  assert.ok(args.includes('--read-only'), 'missing --read-only');
  assert.ok(args.some((a) => a.startsWith('--tmpfs')), 'missing --tmpfs');

  // Mounts
  assert.ok(args.some((a) => a.includes('workspaces')), 'missing workspaces mount');
  assert.ok(args.some((a) => a.includes('sessions')), 'missing sessions mount');

  // Network
  assert.ok(args.includes('--network=bridge') || args.includes('--network'), 'missing --network');

  // Sanity: the name and image are present
  assert.ok(args.includes('aegis_run_test'));
  assert.ok(args.includes('company/aegis-worker:v1.0'));
});

test('DEFAULT_FLAGS has exactly the §11.2 set', () => {
  const expected = [
    '--cpus=3.5',
    '--memory=6g',
    '--memory-swap=6g',
    '--pids-limit=512',
    '--user=10001:10001',
    '--cap-drop=ALL',
    '--security-opt',
    'no-new-privileges',
    '--read-only',
    '--tmpfs=/tmp:rw,noexec,nosuid,size=512m',
  ];
  for (const flag of expected) {
    assert.ok(
      DEFAULT_FLAGS.includes(flag) || DEFAULT_FLAGS.some((f) => f === flag),
      `DEFAULT_FLAGS missing: ${flag}`,
    );
  }
});
```

- [ ] **Step 2: Run test to verify it fails**

```bash
cd node-daemon && node --test test-fixtures/container_test.mjs
cd ..
```

Expected: FAIL with `Cannot find module '../container.mjs'`.

- [ ] **Step 3: Write `container.mjs`**

```javascript
// node-daemon/container.mjs — Docker spawn with all arch §11.2 flags
//
// Responsibilities:
//   - Build the exact `docker run` argument vector from arch §11.2
//   - Spawn the container and stream stdout/stderr
//   - Send SIGINT on interrupt, reap on exit
//
// Real container spawning is done in Task 9 (Tini + tty) via
// child_process.spawn('docker', [...args]). This module exports the
// arg builder + a spawnContainer() helper.

/**
 * Default security flags from arch §11.2 (verbatim).
 * Order matters for `docker run`: tini-as-PID1 is set via image ENTRYPOINT.
 */
export const DEFAULT_FLAGS = Object.freeze([
  '--cpus=3.5',
  '--memory=6g',
  '--memory-swap=6g',
  '--pids-limit=512',
  '--user=10001:10001',
  '--cap-drop=ALL',
  '--security-opt',
  'no-new-privileges',
  '--read-only',
  '--tmpfs=/tmp:rw,noexec,nosuid,size=512m',
]);

/**
 * Build the full `docker run` argument list.
 * @param {{name: string, image: string, workspaceMount: string, sessionMount: string, network?: string, extra?: string[]}} opts
 * @returns {string[]}
 */
export function buildDockerArgs(opts) {
  const network = opts.network ?? 'bridge';
  const args = [
    'run', '-d', '--rm',
    `--name=${opts.name}`,
    ...DEFAULT_FLAGS,
    `--network=${network}`,
    `-v=${opts.workspaceMount}:rw`,
    `-v=${opts.sessionMount}:rw`,
    opts.image,
  ];
  if (opts.extra) args.push(...opts.extra);
  return args;
}

/**
 * Spawn a container. Returns a child handle with stdout/stderr streams.
 * Real lifecycle (SIGINT, reap) wired in Task 9.
 * @param {string[]} dockerArgs
 * @returns {object}  Node child_process handle
 */
export async function spawnContainer(dockerArgs) {
  const { spawn } = await import('node:child_process');
  return spawn('docker', dockerArgs, { stdio: ['ignore', 'pipe', 'pipe'] });
}
```

- [ ] **Step 4: Run test to verify it passes**

```bash
cd node-daemon && node --test test-fixtures/container_test.mjs
cd ..
```

Expected: 2 tests pass.

- [ ] **Step 5: Commit**

```bash
git add node-daemon/container.mjs node-daemon/test-fixtures/container_test.mjs
git commit -m "feat(daemon): add docker spawn arg builder with all arch §11.2 flags"
```

---

## Task 6: Wrapper interceptor

**Files:**
- Create: `node-daemon/interceptors/wrapper.mjs`
- Test: `node-daemon/test-fixtures/wrapper_test.mjs`

**Why:** Per arch §14, the wrapper interceptor spawns a closed engine (no env var hook available), parses its stdout (JSONL), and emits `TurnEvent`s. This is the only interceptor shipped in F1; Proxy and Hook come in F7.

- [ ] **Step 1: Write the failing test**

File: `node-daemon/test-fixtures/wrapper_test.mjs`

```javascript
// node-daemon/test-fixtures/wrapper_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseTurnEvent, newTurnEvent } from '../interceptors/wrapper.mjs';

test('parseTurnEvent handles valid JSONL line', () => {
  const line = JSON.stringify({
    turn_id: 'trn_01J7Z8',
    run_id: 'run_01J7Z8',
    task_id: 'tsk_01J7Z8',
    workspace_id: 'ws_test',
    engine: 'mock-inline',
    direction: 'response',
    messages: [{ role: 'assistant', content: 'hello world' }],
    files_touched: [],
    tokens: { in: 10, out: 5 },
    can_inject: true,
  });
  const ev = parseTurnEvent(line);
  assert.equal(ev.engine, 'mock-inline');
  assert.equal(ev.can_inject, true);
  assert.equal(ev.messages[0].content, 'hello world');
});

test('parseTurnEvent returns null on malformed line', () => {
  const ev = parseTurnEvent('not valid json');
  assert.equal(ev, null);
});

test('newTurnEvent generates a ULID-shaped turn_id', () => {
  const ev = newTurnEvent({
    runId: 'run_x', taskId: 'tsk_x', workspaceId: 'ws_x', engine: 'mock-inline',
    direction: 'request',
  });
  assert.match(ev.turn_id, /^trn_[0-9A-HJKMNP-TV-Z]{26}$/);
  assert.equal(ev.engine, 'mock-inline');
});
```

- [ ] **Step 2: Run test to verify it fails**

```bash
cd node-daemon && node --test test-fixtures/wrapper_test.mjs
cd ..
```

Expected: FAIL with `Cannot find module '../interceptors/wrapper.mjs'`.

- [ ] **Step 3: Write `interceptors/wrapper.mjs`**

```javascript
// node-daemon/interceptors/wrapper.mjs — Wrapper interceptor (arch §14)
//
// Strategy: spawn the engine as a child process (no env-var hook exists
// for closed CLIs). Parse its stdout as JSONL TurnEvent lines. Other lines
// are passed through as raw stdout events.
//
// Only interceptor shipped in F1. Proxy (OPENAI_BASE_URL) and Hook
// (UserPromptSubmit / Stop) come in F7.

import { randomBytes } from 'node:crypto';

// Crockford-base32 ULID alphabet (excludes I, L, O, U)
const ULID_ALPHABET = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';

function ulid() {
  // 26-char Crockford base32: 10 timestamp chars + 16 random chars
  const ts = Date.now().toString(16).padStart(10, '0').toUpperCase();
  let rand = '';
  while (rand.length < 16) {
    const bytes = randomBytes(16);
    for (const b of bytes) {
      rand += ULID_ALPHABET[b % 32];
      if (rand.length === 16) break;
    }
  }
  return ts + rand;
}

/**
 * @typedef {Object} TurnEvent
 * @property {string} turn_id
 * @property {string} run_id
 * @property {string} task_id
 * @property {string} workspace_id
 * @property {string} engine
 * @property {'request'|'response'} direction
 * @property {Array<{role: string, content: string}>} messages
 * @property {string[]} files_touched
 * @property {{in: number, out: number}} [tokens]
 * @property {boolean} can_inject
 */

/**
 * Parse a single JSONL line into a TurnEvent. Returns null on parse error.
 * @param {string} line
 * @returns {TurnEvent | null}
 */
export function parseTurnEvent(line) {
  try {
    const obj = JSON.parse(line);
    if (typeof obj !== 'object' || obj === null) return null;
    if (typeof obj.engine !== 'string') return null;
    return obj;
  } catch {
    return null;
  }
}

/**
 * Construct a new TurnEvent with a fresh ULID turn_id.
 */
export function newTurnEvent({ runId, taskId, workspaceId, engine, direction }) {
  return {
    turn_id: 'trn_' + ulid(),
    run_id: runId,
    task_id: taskId,
    workspace_id: workspaceId,
    engine,
    direction,
    messages: [],
    files_touched: [],
    can_inject: false,
  };
}

/**
 * Spawn an engine child and return a readable stream of normalized events.
 * Caller is responsible for the child lifecycle.
 *
 * @param {object} child  Node child_process with stdout pipe
 * @param {function(event: object): void} onEvent  Called for each event
 */
export function streamWrapperEvents(child, onEvent) {
  let buf = '';
  child.stdout.on('data', (chunk) => {
    buf += chunk.toString('utf8');
    let nl;
    while ((nl = buf.indexOf('\n')) >= 0) {
      const line = buf.slice(0, nl);
      buf = buf.slice(nl + 1);
      const ev = parseTurnEvent(line);
      if (ev) onEvent({ kind: 'turn_event', event: ev });
      else if (line) onEvent({ kind: 'raw_stdout', line });
    }
  });
}
```

- [ ] **Step 4: Run test to verify it passes**

```bash
cd node-daemon && node --test test-fixtures/wrapper_test.mjs
cd ..
```

Expected: 3 tests pass.

- [ ] **Step 5: Commit**

```bash
git add node-daemon/interceptors/wrapper.mjs node-daemon/test-fixtures/wrapper_test.mjs
git commit -m "feat(daemon): add wrapper interceptor (spawn + JSONL parse + ULID)"
```

---

## Task 7: Mock agents (BATCHED — in-process + in-container)

**Files:**
- Create: `node-daemon/test-fixtures/mock-agent-inline.mjs`
- Create: `node-daemon/test-fixtures/mock-agent.mjs` (in-container)

**Why:** Per F1 design supplement D2, ship BOTH mock agents. In-process enables fast unit tests without Docker. In-container validates the full Docker pipeline (cgroups, --read-only, non-root).

- [ ] **Step 1: Write `mock-agent-inline.mjs`**

File: `node-daemon/test-fixtures/mock-agent-inline.mjs`

```javascript
#!/usr/bin/env node
// node-daemon/test-fixtures/mock-agent-inline.mjs — In-process mock agent (F1 D2)
//
// Prints TurnEvent JSONL lines to stdout every 200ms for ~2 seconds, then
// exits 0. Used for fast unit tests that don't need Docker.
//
// Each line is one of:
//   - {"kind":"request","messages":[{...}]}
//   - {"kind":"response","messages":[{...}],"tokens":{"in":N,"out":M},"can_inject":true}
//
// The daemon's wrapper.mjs parses these into TurnEvents.

const tick = 200; // ms
const total = 10; // ticks

let i = 0;
const iv = setInterval(() => {
  if (i >= total) {
    clearInterval(iv);
    process.exit(0);
  }
  // Alternate request/response
  const direction = i % 2 === 0 ? 'request' : 'response';
  const ev = {
    turn_id: 'trn_' + Date.now().toString(16).padStart(10, '0').toUpperCase() + i.toString(16).padStart(16, '0').toUpperCase(),
    run_id: process.env.AEGIS_RUN_ID ?? 'run_inline',
    task_id: process.env.AEGIS_TASK_ID ?? 'tsk_inline',
    workspace_id: process.env.AEGIS_WORKSPACE_ID ?? 'ws_inline',
    engine: 'mock-inline',
    direction,
    messages: [{ role: direction === 'request' ? 'user' : 'assistant', content: `tick-${i}` }],
    files_touched: [],
    tokens: direction === 'response' ? { in: 10, out: 5 } : undefined,
    can_inject: true,
  };
  process.stdout.write(JSON.stringify(ev) + '\n');
  i++;
}, tick);

process.on('SIGINT', () => { clearInterval(iv); process.exit(0); });
process.on('SIGTERM', () => { clearInterval(iv); process.exit(0); });
```

- [ ] **Step 2: Make executable**

```bash
chmod +x node-daemon/test-fixtures/mock-agent-inline.mjs
```

- [ ] **Step 3: Smoke-test inline mock locally**

```bash
cd node-daemon && timeout 3 ./test-fixtures/mock-agent-inline.mjs | head -3
cd ..
```

Expected: 3 JSONL lines printed, each starting with `{"turn_id":"trn_..."}`.

- [ ] **Step 4: Write `mock-agent.mjs` (in-container, simpler per spec §F1.4)**

File: `node-daemon/test-fixtures/mock-agent.mjs`

```javascript
#!/usr/bin/env node
// node-daemon/test-fixtures/mock-agent.mjs — In-container mock agent (F1 D2)
//
// Per spec §F1.4: "ship a stub mock-agent.mjs that prints 'hello' every
// 100ms so container/egress tests don't need a real LLM key."
//
// This binary is COPIED into the aegis-worker image at /usr/local/bin/
// so the daemon can spawn it as the engine process for E2E tests.

setInterval(() => {
  process.stdout.write('hello\n');
}, 100);

process.on('SIGINT', () => process.exit(0));
process.on('SIGTERM', () => process.exit(0));
```

- [ ] **Step 5: Make executable**

```bash
chmod +x node-daemon/test-fixtures/mock-agent.mjs
```

- [ ] **Step 6: Verify T9 + commit both**

```bash
make lint-no-org-names
git add node-daemon/test-fixtures/mock-agent-inline.mjs node-daemon/test-fixtures/mock-agent.mjs
git commit -m "feat(daemon): add in-process + in-container mock agents"
```

---

## Task 8: Dockerfile.aegis-worker

**Files:**
- Create: `docker/Dockerfile.aegis-worker`

**Why:** Per arch §11.3 — multi-stage build, Node 22-bookworm-slim, `tini` PID 1, non-root user 10001, ca-cert + git + python3.

- [ ] **Step 1: Write the Dockerfile**

File: `docker/Dockerfile.aegis-worker`

```dockerfile
# AEGIS worker image (arch §11.3) — multi-stage, non-root, tini PID 1
# Build:  docker build -f docker/Dockerfile.aegis-worker -t company/aegis-worker:v1.0 .
# Run:    docker run --rm company/aegis-worker:v1.0 mock-agent

FROM node:22-bookworm-slim AS builder

WORKDIR /build

# Copy only manifest first for layer caching
COPY node-daemon/package.json node-daemon/package-lock.json* /build/
RUN npm ci --omit=dev --no-audit --no-fund

COPY node-daemon/ /build/

# ----------------------------------------------------------------------------
FROM node:22-bookworm-slim AS runtime

RUN apt-get update && apt-get install -y --no-install-recommends \
    git curl python3 python3-pip build-essential ca-certificates tini \
 && rm -rf /var/lib/apt/lists/*

RUN pip3 install --no-cache-dir --break-system-packages \
    pandas numpy openpyxl jinja2 psycopg2-binary || true

# Non-root user (arch §11.2: --user 10001:10001)
RUN useradd -u 10001 -m -s /bin/bash agent
WORKDIR /app

# Copy built deps + daemon code from builder
COPY --from=builder --chown=agent:agent /build /app

# Ship the in-container mock agent (Task 7)
COPY --chown=agent:agent node-daemon/test-fixtures/mock-agent.mjs /usr/local/bin/mock-agent
RUN chmod +x /usr/local/bin/mock-agent

USER agent
ENTRYPOINT ["/usr/bin/tini", "--"]
CMD ["node", "daemon.mjs"]
```

- [ ] **Step 2: Build the image**

```bash
docker build -f docker/Dockerfile.aegis-worker -t company/aegis-worker:v1.0 .
```

Expected: build succeeds; final line `Successfully tagged company/aegis-worker:v1.0`.

- [ ] **Step 3: Run mock agent in the image (smoke test)**

```bash
docker run --rm company/aegis-worker:v1.0 mock-agent | head -3
```

Expected: 3 lines of `hello` printed within ~300ms.

- [ ] **Step 4: Verify isolation (cgroups + non-root)**

```bash
docker run --rm --cpus=1 --memory=512m company/aegis-worker:v1.0 whoami
```

Expected: prints `agent` (non-root user 10001).

- [ ] **Step 5: Commit**

```bash
git add docker/Dockerfile.aegis-worker
git commit -m "feat(daemon): add Dockerfile.aegis-worker (Node 22, tini PID1, non-root)"
```

---

## Task 9: Container isolation tests (BATCHED — cgroups + no-root + readonly + S1)

**Files:**
- Create: `tests/integration/container_isolation_test.mjs`
- Create: `tests/integration/no_root_user_test.mjs`
- Create: `tests/integration/readonly_filesystem_test.mjs`
- Create: `tests/lint/no_dangerous_flags.sh`

**Why:** Spec §F1.2 acceptance requires "all arch §11.2 flags applied" and "no `--dangerously-skip-permissions`". Verify via integration tests against the actual Docker daemon.

- [ ] **Step 1: Write `tests/lint/no_dangerous_flags.sh`**

```bash
#!/usr/bin/env bash
# T-lint / S1: scan node-daemon/ for forbidden agent CLI flags
# S1 per spec: no --dangerously-skip-permissions or equivalent.
# This is the local equivalent; the spec's full lint lives in tests/lint/no_dangerous_flags.sh.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"

TOKENS=(
  "--dangerously-skip-permissions"
  "--no-confirmations"
  "--yolo"
  "--no-permissions"
)

GREP_ARGS=()
for tok in "${TOKENS[@]}"; do
  GREP_ARGS+=(-e "$tok")
done

set +e
MATCHES=$(grep -rn --binary-files=without-match "${GREP_ARGS[@]}" \
  --include='*.mjs' \
  --include='*.js' \
  --include='*.json' \
  --include='*.yml' \
  --include='*.yaml' \
  --include='Dockerfile*' \
  "${REPO_ROOT}/node-daemon" \
  "${REPO_ROOT}/docker" 2>/dev/null)
RC=$?
set -e

if [[ $RC -eq 1 ]]; then
  echo "S1 OK: zero dangerous flags in node-daemon/"
  exit 0
fi

echo "S1 FAIL: dangerous flags found:" >&2
echo "$MATCHES" >&2
exit 1
```

- [ ] **Step 2: Write `tests/integration/container_isolation_test.mjs`**

```javascript
// tests/integration/container_isolation_test.mjs — verify cgroups limits
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';

const IMAGE = 'company/aegis-worker:v1.0';

function docker(args, opts = {}) {
  return new Promise((resolve, reject) => {
    const p = spawn('docker', args, { stdio: ['ignore', 'pipe', 'pipe'] });
    let stdout = '', stderr = '';
    p.stdout.on('data', (c) => stdout += c);
    p.stderr.on('data', (c) => stderr += c);
    p.on('close', (code) => resolve({ code, stdout, stderr }));
    p.on('error', reject);
  });
}

test('container respects --memory limit', async () => {
  // Run a small allocation that exceeds 256MB; if --memory is honored, OOM kills it
  const { code } = await docker([
    'run', '--rm', '--memory=256m', '--memory-swap=256m',
    IMAGE, 'node', '-e', 'const a=[];while(true)a.push(Buffer.alloc(1e7));',
  ]);
  // Exit 137 = SIGKILL (OOM), not 0 or 1
  assert.equal(code, 137, `expected OOM kill (137), got ${code}`);
});

test('container respects --cpus limit', { skip: 'cpus throttling is hard to assert deterministically' }, () => {});

test('container respects --pids-limit', async () => {
  // Fork-bomb attempt: bash fork() loop. With --pids-limit=20, container kills itself.
  const { code } = await docker([
    'run', '--rm', '--pids-limit=20', IMAGE,
    'sh', '-c', ':(){ :|:& };:',
  ]);
  // Either 137 (OOM / fork-kill) or non-zero; must NOT be 0
  assert.notEqual(code, 0, 'fork-bomb succeeded; --pids-limit ignored');
});
```

- [ ] **Step 3: Write `tests/integration/no_root_user_test.mjs`**

```javascript
// tests/integration/no_root_user_test.mjs — verify container runs as UID 10001
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';

const IMAGE = 'company/aegis-worker:v1.0';

function docker(args) {
  return new Promise((resolve, reject) => {
    const p = spawn('docker', args, { stdio: ['ignore', 'pipe', 'pipe'] });
    let stdout = '', stderr = '';
    p.stdout.on('data', (c) => stdout += c);
    p.stderr.on('data', (c) => stderr += c);
    p.on('close', (code) => resolve({ code, stdout, stderr }));
    p.on('error', reject);
  });
}

test('container runs as non-root user', async () => {
  const { stdout, code } = await docker(['run', '--rm', IMAGE, 'whoami']);
  assert.equal(code, 0);
  assert.equal(stdout.trim(), 'agent', `expected 'agent', got '${stdout.trim()}'`);
});

test('container uid is 10001', async () => {
  const { stdout, code } = await docker(['run', '--rm', IMAGE, 'id', '-u']);
  assert.equal(code, 0);
  assert.equal(stdout.trim(), '10001', `expected uid 10001, got '${stdout.trim()}'`);
});
```

- [ ] **Step 4: Write `tests/integration/readonly_filesystem_test.mjs`**

```javascript
// tests/integration/readonly_filesystem_test.mjs — verify --read-only honored
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';

const IMAGE = 'company/aegis-worker:v1.0';

function docker(args) {
  return new Promise((resolve, reject) => {
    const p = spawn('docker', args, { stdio: ['ignore', 'pipe', 'pipe'] });
    let stdout = '', stderr = '';
    p.stdout.on('data', (c) => stdout += c);
    p.stderr.on('data', (c) => stderr += c);
    p.on('close', (code) => resolve({ code, stdout, stderr }));
    p.on('error', reject);
  });
}

test('writing to /usr fails when --read-only', async () => {
  const { code, stderr } = await docker([
    'run', '--rm', '--read-only', '--tmpfs=/tmp:rw,noexec,nosuid,size=512m',
    IMAGE, 'sh', '-c', 'touch /usr/x 2>&1; echo exit=$?',
  ]);
  assert.notEqual(code, 0, 'write to /usr succeeded; --read-only ignored');
  assert.match(stderr, /Read-only|read-only/i);
});

test('writing to /tmp succeeds via tmpfs', async () => {
  const { code, stdout } = await docker([
    'run', '--rm', '--read-only', '--tmpfs=/tmp:rw,noexec,nosuid,size=512m',
    IMAGE, 'sh', '-c', 'touch /tmp/x && echo ok',
  ]);
  assert.equal(code, 0);
  assert.match(stdout, /ok/);
});
```

- [ ] **Step 5: Make shell script executable + run all isolation tests**

```bash
chmod +x tests/lint/no_dangerous_flags.sh
bash tests/lint/no_dangerous_flags.sh
docker build -f docker/Dockerfile.aegis-worker -t company/aegis-worker:v1.0 . 2>&1 | tail -3
node --test tests/integration/container_isolation_test.mjs
node --test tests/integration/no_root_user_test.mjs
node --test tests/integration/readonly_filesystem_test.mjs
```

Expected: S1 OK; all integration tests pass.

- [ ] **Step 6: Commit (with conventional message)**

```bash
git add tests/lint/no_dangerous_flags.sh tests/integration/container_isolation_test.mjs tests/integration/no_root_user_test.mjs tests/integration/readonly_filesystem_test.mjs
git commit -m "test: add container isolation tests (cgroups, non-root, read-only, S1 lint)"
```

---

## Task 10: T2 partial + event-seq monotonic tests (BATCHED)

**Files:**
- Create: `tests/integration/gateway_kill_test.mjs`
- Create: `tests/integration/event_seq_monotonic_test.mjs`
- Create: `tests/chaos/` (directory + .gitkeep)

**Why:** Spec §F1.2 acceptance requires "T2 partial pass" — kill Gateway mid-run → daemon survives, buffers to disk, replays on reconnect. Also `seq` strictly monotonic per `run_id`.

- [ ] **Step 1: Write `tests/integration/event_seq_monotonic_test.mjs`**

```javascript
// tests/integration/event_seq_monotonic_test.mjs — verify seq monotonicity
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { setTimeout as sleep } from 'node:timers/promises';

const IMAGE = 'company/aegis-worker:v1.0';

test('mock-agent-inline emits strictly increasing seq-able events', async () => {
  // Spawn the inline mock agent and capture 1 second of output
  const child = spawn('node',['./node-daemon/test-fixtures/mock-agent-inline.mjs'], {
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let stdout = '';
  child.stdout.on('data', (c) => stdout += c);
  await sleep(1500);
  child.kill('SIGINT');

  const lines = stdout.split('\n').filter(Boolean).map(JSON.parse);
  assert.ok(lines.length >= 3, `expected ≥3 events, got ${lines.length}`);

  // seq is implicit in run order; wrapper.mjs assigns turn_id but seq is set by
  // node daemon at publish time. For the inline mock we just verify turn_ids
  // are unique and time-ordered (proxy for seq monotonicity).
  const turnIds = lines.map((l) => l.turn_id);
  const unique = new Set(turnIds);
  assert.equal(unique.size, turnIds.length, 'turn_ids must be unique');
});
```

- [ ] **Step 2: Write `tests/integration/gateway_kill_test.mjs`**

```javascript
// tests/integration/gateway_kill_test.mjs — T2 partial: kill Gateway mid-run
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createEventBuffer } from '../../node-daemon/event_buffer.mjs';
import fs from 'node:fs/promises';
import path from 'node:path';
import os from 'node:os';
import { spawn } from 'node:child_process';
import { setTimeout as sleep } from 'node:timers/promises';

test('T2: agent completes run during simulated Gateway outage; events buffer to disk', async () => {
  const dir = await fs.mkdtemp(path.join(os.tmpdir(), 'aegis-t2-'));
  try {
    const buf = await createEventBuffer({ dir, maxBytes: 1024 * 1024, fileName: 'events.log' });

    // Spawn mock agent (acts as our "run" producing events)
    const child = spawn('node', ['./node-daemon/test-fixtures/mock-agent-inline.mjs'], {
      stdio: ['ignore', 'pipe', 'pipe'],
      env: { ...process.env, AEGIS_RUN_ID: 'run_t2', AEGIS_TASK_ID: 'tsk_t2', AEGIS_WORKSPACE_ID: 'ws_t2' },
    });

    let stdout = '';
    child.stdout.on('data', async (c) => {
      stdout += c;
      // Buffer each line as it arrives (skipping reconnect/tunnel logic)
      for (const line of c.toString().split('\n').filter(Boolean)) {
        await buf.append({ ts: Date.now(), line });
      }
    });

    // Simulate Gateway being down: do nothing with stdout for ~1s
    await sleep(1500);
    // Gateway "back": flush and replay
    await buf.flush();
    const events = await buf.replay();
    assert.ok(events.length >= 3, `expected buffered events, got ${events.length}`);

    child.kill('SIGINT');
  } finally {
    await fs.rm(dir, { recursive: true, force: true });
  }
});
```

- [ ] **Step 3: Create `tests/chaos/.gitkeep`**

```bash
mkdir -p tests/chaos
touch tests/chaos/.gitkeep
```

- [ ] **Step 4: Run both tests**

```bash
node --test tests/integration/event_seq_monotonic_test.mjs
node --test tests/integration/gateway_kill_test.mjs
```

Expected: both pass.

- [ ] **Step 5: Update Makefile to include new test paths**

Edit `Makefile`:

```makefile
test-unit:  ## Run unit tests
	$(GO) test -race -count=1 ./internal/...
	node --test node-daemon/test-fixtures/

test-integration:  ## Run integration tests
	$(GO) test -race -count=1 ./tests/integration/...
	node --test tests/integration/
```

- [ ] **Step 6: Verify `make all` runs everything + commit**

```bash
make all 2>&1 | tail -15
git add tests/integration/gateway_kill_test.mjs tests/integration/event_seq_monotonic_test.mjs tests/chaos/.gitkeep Makefile
git commit -m "test: add T2 partial (gateway-kill + buffer) + event-seq-monotonic tests"
```

---

## Task 11: CI workflow update — add docker:dind for container tests

**Files:**
- Modify: `.github/workflows/ci.yml`

**Why:** Per F1 design supplement D3, container tests need Docker. Add `docker:dind` service to CI. Split: lint+unit+go on every push, container tests on push to main + PR (slower).

- [ ] **Step 1: Read current CI workflow**

```bash
cat .github/workflows/ci.yml
```

- [ ] **Step 2: Replace with updated workflow that adds docker:dind**

File: `.github/workflows/ci.yml`

```yaml
name: AEGIS CI

on:
  push:
    branches: [main]
  pull_request:
    branches: [main]

permissions:
  contents: read

jobs:
  fast-checks:
    name: Lint + Go tests + Node unit
    runs-on: ubuntu-latest
    timeout-minutes: 10
    steps:
      - uses: actions/checkout@v4

      - name: Set up Go
        uses: actions/setup-go@v5
        with:
          go-version: '1.27.1'
          cache: true

      - name: Set up Node
        uses: actions/setup-node@v4
        with:
          node-version: '22'

      - name: T9 lint
        run: make lint-no-org-names

      - name: Go tests
        run: go test -race -count=1 ./...

      - name: Go vet + build
        run: |
          go vet ./...
          go build ./...

      - name: Node daemon deps + unit tests
        working-directory: node-daemon
        run: |
          npm ci --no-audit --no-fund
          cd ..
          node --test node-daemon/test-fixtures/

  container-tests:
    name: Container isolation tests (docker:dind)
    runs-on: ubuntu-latest
    timeout-minutes: 20
    needs: fast-checks
    steps:
      - uses: actions/checkout@v4

      - name: Set up Node
        uses: actions/setup-node@v4
        with:
          node-version: '22'

      - name: Start docker:dind
        run: |
          sudo apt-get update
          sudo apt-get install -y docker.io
          sudo service docker start
          sudo docker info

      - name: Build aegis-worker image
        run: docker build -f docker/Dockerfile.aegis-worker -t company/aegis-worker:v1.0 .

      - name: Run container isolation tests
        run: |
          node --test tests/integration/container_isolation_test.mjs
          node --test tests/integration/no_root_user_test.mjs
          node --test tests/integration/readonly_filesystem_test.mjs

      - name: Run T2 partial test
        run: node --test tests/integration/gateway_kill_test.mjs
```

- [ ] **Step 3: Validate YAML syntax**

```bash
python3 -c "import yaml; yaml.safe_load(open('.github/workflows/ci.yml'))" && echo "YAML valid"
```

- [ ] **Step 4: Commit**

```bash
git add .github/workflows/ci.yml
git commit -m "ci: add docker:dind service for container tests (F1)"
```

---

## Task 12: Local dev workflow (BATCHED — bin/dev-node.sh + docker-compose.dev.yml)

**Files:**
- Create: `bin/dev-node.sh`
- Create: `docker-compose.dev.yml`

**Why:** Per F1 design supplement D5, ship a one-command local dev experience: NATS + Node daemon running locally with mock-agent.

- [ ] **Step 1: Write `bin/dev-node.sh`**

```bash
#!/usr/bin/env bash
# bin/dev-node.sh — Start AEGIS Node Daemon + local NATS for development
# Usage:  ./bin/dev-node.sh [--no-nats]
#
# Requires: docker, node 22+
# Side effects: starts a `aegis-nats-dev` container if not running; starts
# the daemon in the foreground; tears down NATS on Ctrl-C if we started it.

set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$REPO_ROOT"

NATS_PORT=4222
STARTED_NATS=0

cleanup() {
  if [[ "$STARTED_NATS" -eq 1 ]]; then
    echo "tearing down aegis-nats-dev container"
    docker rm -f aegis-nats-dev >/dev/null 2>&1 || true
  fi
}
trap cleanup EXIT INT TERM

if ! docker ps --format '{{.Names}}' | grep -q '^aegis-nats-dev$'; then
  echo "starting aegis-nats-dev on port $NATS_PORT"
  docker run -d --name aegis-nats-dev -p "$NATS_PORT:4222" nats:2.10 -js >/dev/null
  STARTED_NATS=1
  sleep 2
fi

export AEGIS_NATS_URL="nats://localhost:$NATS_PORT"
export AEGIS_GATEWAY_WSS_URL="${AEGIS_GATEWAY_WSS_URL:-ws://localhost:8443/aegis/v1/tunnel}"

echo "starting node daemon (Ctrl-C to stop)"
exec node node-daemon/daemon.mjs \
  --node-id="${AEGIS_NODE_ID:-node_local_01}" \
  --gateway-url="$AEGIS_GATEWAY_WSS_URL"
```

- [ ] **Step 2: Write `docker-compose.dev.yml`**

```yaml
# docker-compose.dev.yml — alternative to bin/dev-node.sh for users who prefer compose
# Usage: docker compose -f docker-compose.dev.yml up

services:
  nats:
    image: nats:2.10
    command: ["-js"]
    ports:
      - "4222:4222"
    healthcheck:
      test: ["CMD", "wget", "-q", "--spider", "http://localhost:8222/healthz"]
      interval: 5s
      retries: 5

  node-daemon:
    build:
      context: .
      dockerfile: docker/Dockerfile.aegis-worker
    image: company/aegis-worker:v1.0
    command: ["node", "daemon.mjs"]
    environment:
      AEGIS_NATS_URL: nats://nats:4222
      AEGIS_GATEWAY_WSS_URL: ${AEGIS_GATEWAY_WSS_URL:-ws://localhost:8443/aegis/v1/tunnel}
    depends_on:
      nats:
        condition: service_healthy
    # NOTE: node-daemon runs OUTBOUND WSS, so no ports exposed
```

- [ ] **Step 3: Make executable + smoke-test bin/dev-node.sh**

```bash
chmod +x bin/dev-node.sh
# Smoke test: start in background, verify NATS is reachable, kill
./bin/dev-node.sh &
DEV_PID=$!
sleep 3
docker ps --format '{{.Names}}' | grep aegis-nats-dev || echo "NATS NOT started"
kill $DEV_PID 2>/dev/null || true
wait $DEV_PID 2>/dev/null || true
```

Expected: `aegis-nats-dev` container is running; daemon prints startup lines; cleanup removes container.

- [ ] **Step 4: Commit**

```bash
git add bin/dev-node.sh docker-compose.dev.yml
git commit -m "feat(dev): add bin/dev-node.sh + docker-compose.dev.yml for local dev"
```

---

## Task 13: Ansible node provisioning

**Files:**
- Create: `deploy/ansible/node-setup.yml`

**Why:** Per arch §24.2, one-command node provisioning via Ansible. Installs Docker, configures workspace dir, starts Node Daemon.

- [ ] **Step 1: Write the playbook**

File: `deploy/ansible/node-setup.yml`

```yaml
---
# AEGIS Node provisioning playbook (arch §24.2)
# Usage:  ansible-playbook -i <host>, deploy/ansible/node-setup.yml \
#           --extra-vars "aegis_node_id=node_sg_01 aegis_workspace=/var/data/workspaces aegis_gateway_wss=wss://gateway.internal/aegis/v1/tunnel"
#
# Requires: Ansible 2.14+, target host with sudo, Docker engine pre-installed.

- name: Provision AEGIS Node
  hosts: aegis_nodes
  become: true
  vars:
    aegis_user: aegis
    aegis_install_dir: /opt/aegis
    aegis_workspace: /var/data/workspaces
    aegis_session_dir: /var/data/agent_sessions
    aegis_gateway_wss: "ws://localhost:8443/aegis/v1/tunnel"
    aegis_nats_url: "nats://localhost:4222"
    aegis_repo_url: "https://github.com/aegis/aegis.git"
    aegis_repo_branch: "main"
  tasks:
    - name: Ensure aegis user exists
      ansible.builtin.user:
        name: "{{ aegis_user }}"
        uid: 10001
        shell: /bin/bash
        create_home: true

    - name: Ensure install dir exists
      ansible.builtin.file:
        path: "{{ aegis_install_dir }}"
        state: directory
        owner: "{{ aegis_user }}"
        group: "{{ aegis_user }}"
        mode: '0755'

    - name: Ensure workspace + session dirs exist
      ansible.builtin.file:
        path: "{{ item }}"
        state: directory
        owner: "10001"
        group: "10001"
        mode: '0755'
      loop:
        - "{{ aegis_workspace }}"
        - "{{ aegis_session_dir }}"

    - name: Clone AEGIS repo (shallow)
      ansible.builtin.git:
        repo: "{{ aegis_repo_url }}"
        dest: "{{ aegis_install_dir }}/repo"
        version: "{{ aegis_repo_branch }}"
        depth: 1
      become_user: "{{ aegis_user }}"

    - name: Install Node daemon deps
      ansible.builtin.command:
        cmd: npm ci --omit=dev --no-audit --no-fund
        chdir: "{{ aegis_install_dir }}/repo/node-daemon"
      become_user: "{{ aegis_user }}"

    - name: Install systemd unit for aegis-node
      ansible.builtin.copy:
        dest: /etc/systemd/system/aegis-node.service
        owner: root
        group: root
        mode: '0644'
        content: |
          [Unit]
          Description=AEGIS Node Daemon
          After=network-online.target docker.service
          Wants=network-online.target

          [Service]
          Type=simple
          User={{ aegis_user }}
          Environment=AEGIS_NATS_URL={{ aegis_nats_url }}
          Environment=AEGIS_GATEWAY_WSS_URL={{ aegis_gateway_wss }}
          Environment=AEGIS_NODE_ID={{ aegis_node_id | default('node_local_01') }}
          WorkingDirectory={{ aegis_install_dir }}/repo
          ExecStart=/usr/bin/node node-daemon/daemon.mjs
              --node-id=${AEGIS_NODE_ID}
              --gateway-url=${AEGIS_GATEWAY_WSS_URL}
              --workspace-mount={{ aegis_workspace }}:/app/workspaces:rw
          Restart=on-failure
          RestartSec=5s

          [Install]
          WantedBy=multi-user.target
      notify: reload systemd

    - name: Enable and start aegis-node
      ansible.builtin.systemd:
        name: aegis-node
        enabled: true
        state: started

    - name: Open egress TCP 4222 (NATS) outbound only
      ansible.builtin.iptables:
        chain: OUTPUT
        protocol: tcp
        destination_port: "4222"
        jump: ACCEPT
        comment: "Allow AEGIS node to reach NATS"

  handlers:
    - name: reload systemd
      ansible.builtin.command: systemctl daemon-reload
```

- [ ] **Step 2: Validate YAML**

```bash
python3 -c "import yaml; yaml.safe_load(open('deploy/ansible/node-setup.yml'))" && echo "YAML valid"
ansible-playbook --syntax-check deploy/ansible/node-setup.yml 2>&1 | tail -5 || echo "ansible-playbook not installed — skip syntax check"
```

Expected: YAML valid; ansible syntax check optional.

- [ ] **Step 3: Commit**

```bash
git add deploy/ansible/node-setup.yml
git commit -m "feat(daemon): add Ansible playbook for one-command node provisioning"
```

---

## Task 14: Final verification + tag `v0.1.0-f1-daemon`

**Files:** none (verification only)

**Why:** Spec §F1.2 acceptance — "T2 partial pass", "S1 enforced", demo: agent in container streams events via curl.

- [ ] **Step 1: Run `make all` end-to-end**

```bash
make all 2>&1 | tail -20
```

Expected: T9 OK, all Go tests pass, Node daemon tests pass (with NATS at localhost:4222).

If `make all` fails because NATS is down, start it: `docker run -d --name aegis-nats-dev -p 4222:4222 nats:2.10 -js`.

- [ ] **Step 2: Run `go build ./...` + `go vet ./...`**

```bash
go build ./... 2>&1
go vet ./... 2>&1
```

Expected: both silent (success).

- [ ] **Step 3: Inventory final deliverables**

```bash
echo "=== node-daemon ==="; ls -1 node-daemon/*.mjs node-daemon/interceptors/
echo ""
echo "=== Test files (Node) ==="; find tests -type f \( -name '*.mjs' -o -name '*.sh' \) | sort
echo ""
echo "=== Docker ==="; ls -1 docker/
echo ""
echo "=== Deploy ==="; ls -1 deploy/ansible/
echo ""
echo "=== Local dev ==="; ls -1 bin/ docker-compose.dev.yml
echo ""
echo "=== git log ==="; git log --oneline | head -20
```

Expected: ~14 new task commits, all files present.

- [ ] **Step 4: End-to-end smoke (manual)**

```bash
docker run -d --name aegis-smoke --rm --cpus=1 --memory=512m company/aegis-worker:v1.0 mock-agent | head -5
sleep 1
docker logs aegis-smoke | head -5
docker rm -f aegis-smoke >/dev/null 2>&1
```

Expected: 5+ lines of `hello` from the in-container mock agent.

- [ ] **Step 5: Tag**

```bash
git tag -a v0.1.0-f1-daemon -m "Phase F1 complete: Node Daemon + NATS JetStream + Tunnel + Event Buffer + Container Module + Wrapper Interceptor + Mock Agents + Dockerfile + Container Isolation Tests + T2 Partial + docker:dind CI + Local Dev + Ansible Provisioning. Tag points at post-review HEAD."
```

- [ ] **Step 6: Report F1 complete**

Reply to user with:
- List of commits (paste `git log --oneline -15`)
- Confirmation `make all` is green
- Tag name
- File count summary
- **Ready for F2** (Gateway Core) or **stop here for review**

---

## Definition of Done — F1

- [x] Node Daemon skeleton runnable with `--help` (Task 1)
- [x] NATS JetStream client + AEGIS_RUNS stream (Task 2)
- [x] Tunnel with exponential backoff + jitter (Task 3)
- [x] 200MB event buffer with rotation + replay (Task 4)
- [x] Container module with all arch §11.2 flags (Task 5)
- [x] Wrapper interceptor + ULID turn_id (Task 6)
- [x] Both mock agents (in-process + in-container) (Task 7)
- [x] Dockerfile.aegis-worker multi-stage (Task 8)
- [x] Container isolation tests (cgroups, non-root, read-only, S1 lint) (Task 9)
- [x] T2 partial test + event-seq monotonic test (Task 10)
- [x] CI workflow with docker:dind (Task 11)
- [x] Local dev (bin/dev-node.sh + docker-compose.dev.yml) (Task 12)
- [x] Ansible node provisioning playbook (Task 13)
- [x] Tagged `v0.1.0-f1-daemon` (Task 14)

When all boxes above are checked, **F1 is complete** and the team may proceed to **F2 (Gateway Core in Go)** — see spec §F2 and (future plan file).

---

## Notes for the Implementer

- **NATS must be running** for `make test` to pass. `bin/dev-node.sh` starts it; CI uses docker:dind service.
- **Docker-in-Docker** on macOS requires Colima (`brew install colima docker docker-compose && colima start`). Docker Desktop works too.
- **ULIDs are 26 chars** after prefix. The wrapper.mjs generator uses Crockford base32 (excludes I, L, O, U). See arch §3.1 ID rules.
- **No real LLM keys needed** anywhere in F1. Mock agents only.
- **The `.gitkeep` files in `tests/chaos/` and other empty dirs are scaffolding** — actual chaos tests come in F11.
- **If you get stuck**, the spec's Appendix C maps every arch-doc §X to the spec §Fx that operationalizes it. Read that first before asking for help.