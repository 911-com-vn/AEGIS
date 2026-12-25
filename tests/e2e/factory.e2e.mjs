// End-to-end factory runs over the real path: gateway, Postgres, Redis, NATS
// with TLS and a password, node daemon, the in-container entry point
// (agent-run.mjs) and Claude's stream-json output. Only `docker` and `claude`
// are stand-ins.
//
//   E2E_PG_ADMIN_DSN=postgres://postgres:aegis@127.0.0.1:5432/postgres \
//     node --test tests/e2e/factory.e2e.mjs
//
// Needs psql, redis-server, openssl, go and nats-server (E2E_NATS_SERVER).

import { test, before, after } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, execFileSync } from 'node:child_process';
import { mkdtempSync, writeFileSync, readFileSync, chmodSync, mkdirSync, openSync, rmSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join, resolve, dirname } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = resolve(dirname(fileURLToPath(import.meta.url)), '../..');
const work = mkdtempSync(join(tmpdir(), 'aegis-e2e-'));
const GATEWAY = 'http://127.0.0.1:8443';
const children = [];
let token;
let factorySeq = 0;

const freePort = () => new Promise((done) => {
  const s = createServer().listen(0, '127.0.0.1', () => {
    const { port } = s.address();
    s.close(() => done(port));
  });
});

const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function start(name, cmd, args, env = {}, cwd = work) {
  const log = openSync(join(work, `${name}.log`), 'a');
  const child = spawn(cmd, args, { cwd, env: { ...process.env, ...env }, stdio: ['ignore', log, log], detached: true });
  children.push(child);
  return child;
}

async function waitFor(what, probe, timeoutMs = 60_000) {
  const deadline = Date.now() + timeoutMs;
  let last;
  while (Date.now() < deadline) {
    try {
      const v = await probe();
      if (v) return v;
    } catch (err) {
      last = err;
    }
    await sleep(250);
  }
  throw new Error(`timed out waiting for ${what}${last ? ': ' + last.message : ''}`);
}

function script(path, body) {
  writeFileSync(path, body);
  chmodSync(path, 0o755);
}

async function api(method, path, body) {
  const res = await fetch(GATEWAY + path, {
    method,
    headers: {
      Authorization: `Bearer ${token}`,
      'Content-Type': 'application/json',
      'Idempotency-Key': `e2e-${Math.random().toString(36).slice(2)}`,
    },
    body: body ? JSON.stringify(body) : undefined,
  });
  const text = await res.text();
  assert.ok(res.ok, `${method} ${path} -> ${res.status} ${text.slice(text.indexOf("diagnostics") > 0 ? text.indexOf("diagnostics") : 0, 2000 + Math.max(0, text.indexOf("diagnostics")))}`);
  return text ? JSON.parse(text) : {};
}

before(async () => {
  const admin = process.env.E2E_PG_ADMIN_DSN;
  assert.ok(admin, 'E2E_PG_ADMIN_DSN is required');
  const db = `aegis_e2e_${process.pid}`;
  execFileSync('psql', [admin, '-qc', `CREATE DATABASE ${db}`]);
  const dsn = new URL(admin);
  dsn.pathname = `/${db}`;
  execFileSync(join(root, 'db/migrations/run.sh'), { env: { ...process.env, DATABASE_URL: dsn.href }, stdio: 'ignore' });

  const redisPort = await freePort();
  start('redis', 'redis-server', ['--port', String(redisPort), '--save', '', '--appendonly', 'no']);

  // NATS exactly as deploy/nats ships it: TLS from a private CA, plus a password.
  const tls = join(work, 'tls');
  execFileSync(join(root, 'deploy/nats/gen-certs.sh'), [tls], { stdio: 'ignore' });
  const natsPort = await freePort();
  const conf = readFileSync(join(root, 'deploy/nats/nats-server.conf'), 'utf8')
    .replace('port: 4222', `port: ${natsPort}`)
    .replace('/var/lib/nats', join(work, 'jetstream'))
    .replaceAll('/etc/nats/tls', tls);
  writeFileSync(join(work, 'nats.conf'), conf);
  start('nats', process.env.E2E_NATS_SERVER || 'nats-server', ['-c', join(work, 'nats.conf')], { NATS_PASSWORD: 'e2e-password' });
  const natsURL = `tls://aegis:e2e-password@localhost:${natsPort}`;

  const bin = join(work, 'bin');
  mkdirSync(bin);
  mkdirSync(join(work, 'sessions', 'hooks'), { recursive: true });
  mkdirSync(join(work, 'workspace'));
  // `docker run … -e=K=V … image node /app/agent-run.mjs` runs the same entry
  // point on the host with that environment.
  script(join(bin, 'docker'), `#!/usr/bin/env node
const { spawnSync } = require('node:child_process');
const args = process.argv.slice(2);
if (args[0] !== 'run') process.exit(0);
const env = { ...process.env, AEGIS_WORKDIR: ${JSON.stringify(join(work, 'workspace'))} };
for (const a of args) {
  if (a.startsWith('-e=')) { const kv = a.slice(3); const i = kv.indexOf('='); env[kv.slice(0, i)] = kv.slice(i + 1); }
}
process.exit(spawnSync(process.execPath, [${JSON.stringify(join(root, 'node-daemon/agent-run.mjs'))}], { env, stdio: 'inherit' }).status ?? 1);
`);
  for (const cli of ['claude', 'codex', 'agy']) {
    script(join(bin, cli), `#!/usr/bin/env node
require(${JSON.stringify(join(root, 'tests/e2e/fake_claude.cjs'))});
`);
  }

  const gatewayBin = join(work, 'gatewayd');
  execFileSync('go', ['build', '-o', gatewayBin, './cmd/gatewayd'], { cwd: root, stdio: 'inherit' });
  start('gateway', gatewayBin, [], {
    AEGIS_DEV_AUTH: '1',
    AEGIS_PG_DSN: dsn.href,
    AEGIS_REDIS_ADDR: `127.0.0.1:${redisPort}`,
    AEGIS_NATS_URL: natsURL,
    AEGIS_NODE_TOKEN: 'e2e-node-token',
    SSL_CERT_FILE: join(tls, 'ca.pem'),
  });
  await waitFor('the gateway', async () => (await fetch(`${GATEWAY}/healthz`)).ok);
  token = (await (await fetch(`${GATEWAY}/api/dev-auth/token`, { method: 'POST' })).json()).token;

  start('node', process.execPath, [join(root, 'node-daemon/daemon.mjs'), '--node-id=node_e2e',
    `--workspace-mount=${join(work, 'workspace')}:/app/workspaces`], {
    PATH: `${bin}:${process.env.PATH}`,
    HOME: join(work, 'home'),
    AEGIS_NATS_URL: natsURL,
    AEGIS_NODE_TOKEN: 'e2e-node-token',
    NODE_EXTRA_CA_CERTS: join(tls, 'ca.pem'),
    AEGIS_AGENT_SESSIONS: join(work, 'sessions'),
    ANTHROPIC_API_KEY: 'e2e-not-a-real-key',
    OPENAI_API_KEY: 'e2e-not-a-real-key',
  });
  await waitFor('the node to register', async () => (await api('GET', '/api/v1/nodes')).items?.some((n) => n.id === 'node_e2e'));
}, { timeout: 180_000 });

after(() => {
  for (const c of children.reverse()) {
    try { process.kill(-c.pid, 'SIGKILL'); } catch { /* already gone */ }
  }
  if (process.env.E2E_KEEP) console.log('kept', work);
  else rmSync(work, { recursive: true, force: true });
});

const workerFile = (role, text) => `---\nworkerRole: ${role}\n---\n\n${text}\n`;

async function runWorkItem(blueprint, { body = 'Please build it.', decisions = [], workers = {} } = {}) {
  const pending = [...decisions];
  const decided = new Set();
  const name = `e2e-${++factorySeq}`;
  const factory = await api('POST', '/api/v1/factories', {
    workspace_id: 'ws_default', name, alias: name, source: 'managed',
    definition: { files: [
      { path: 'factory.yaml', content: `schemaVersion: "0.2.0"
name: ${name}
repositories:
  - owner: acme
    name: demo-app
workerDefaults:
  model: demo-model
x-aegis:
  budget:
    maxUsdPerTask: 5.0
${blueprint}` },
      { path: 'workers/foreman/worker.md', content: workerFile('foreman', 'You are the foreman.') },
      { path: 'workers/impl/worker.md', content: workerFile('custom', 'You are the implementer.') },
      ...Object.entries(workers).map(([worker, engine]) => ({
        path: `workers/${worker}/worker.md`,
        content: `---\nworkerRole: custom\nx-aegis:\n  engine: ${engine}\n---\n\nYou are the ${worker}.\n`,
      })),
    ] },
  });
  const factoryID = factory.id ?? factory.factory?.id;
  const created = await api('POST', `/api/v1/factories/${factoryID}/work-items`, { title: 'Ship it', body, budget_usd: 5 });
  const id = created.id ?? created.work_item?.id;
  try {
    return await waitFor('the work item to settle', async () => {
      const got = await api('GET', `/api/v1/work-items/${id}`);
      const item = got.work_item ?? got;
      if (item.state === 'awaiting_gate' && pending.length) {
        const list = await api('GET', '/api/v1/approvals');
        const open = (list.items ?? list.approvals ?? []).find((a) =>
          a.State === 'pending' && a.Payload?.work_item_id === id && !decided.has(a.ID));
        if (open) {
          decided.add(open.ID);
          const d = pending.shift();
          await api('POST', `/api/v1/approvals/${open.ID}/decision`, d);
        }
        return null;
      }
      if (!['done', 'failed', 'blocked', 'cancelled', 'awaiting_human'].includes(item.state)) return null;
      const events = await api('GET', `/api/v1/work-items/${id}/events`);
      return { item, events: events.items ?? events.events ?? [] };
    }, 90_000);
  } catch (err) {
    for (const n of ['gateway', 'node']) console.log(`--- ${n}.log\n` + readFileSync(join(work, `${n}.log`), 'utf8').split('\n').slice(-40).join('\n'));
    throw err;
  }
}

const completedSummaries = (events) => events.filter((e) => e.type === 'stage.completed').map((e) => e.payload?.summary);

test('a two-stage factory runs to done and records each stage result', { timeout: 120_000 }, async () => {
  const { item, events } = await runWorkItem(`blueprint:
  worker: foreman
  start:
    to: spec
  stages:
    spec:
      worker: foreman
      prompt: Write the specification.
      to: implement
    implement:
      worker: impl
      prompt: Implement the specification.
      to: end
`);
  assert.equal(item.state, 'done', JSON.stringify(events.slice(-4)));
  assert.deepEqual(completedSummaries(events), ['did: Write the specification.', 'did: Implement the specification.']);
});

const spec = `blueprint:
  worker: foreman
  start:
    to: spec
  stages:
    spec:
      worker: foreman
      prompt: Write the specification.
`;

test('a conditional edge goes where the foreman decided', { timeout: 120_000 }, async () => {
  const { item, events } = await runWorkItem(spec + `      to:
        - stage: implement
          when: code is needed
        - stage: review
          when: it only needs a review
    implement:
      worker: impl
      prompt: Implement the specification.
      to: end
    review:
      worker: impl
      prompt: Review the specification.
      to: end
`, { body: 'choose=review' });
  assert.equal(item.state, 'done', JSON.stringify(events.slice(-4)));
  assert.deepEqual(completedSummaries(events), ['did: Write the specification.', 'did: Review the specification.']);
});

test('a rejected conditional gate reworks the stage, and approval moves on', { timeout: 120_000 }, async () => {
  const { item, events } = await runWorkItem(spec + `      gates:
        risk_gate:
          when: the change is risky
          prompt: Approve the specification?
          outputs: approved, changes_requested
      to: end
`, { decisions: [{ decision: 'deny', reason: 'add the rollback plan' }, { decision: 'approve' }] });
  assert.equal(item.state, 'done', JSON.stringify(events.slice(-4)));
  assert.equal(completedSummaries(events).length, 2);
  assert.equal(events.filter((e) => e.type === 'gate.opened').length, 2);
});

test('every stage of a nested group runs', { timeout: 120_000 }, async () => {
  const { item, events } = await runWorkItem(spec + `      to: build
    build:
      worker: impl
      start:
        to: code
      stages:
        code:
          worker: impl
          prompt: Code the change.
          to: verify
        verify:
          worker: impl
          prompt: Test the change.
          to: end
      to: end
`);
  assert.equal(item.state, 'done', JSON.stringify(events.slice(-4)));
  assert.deepEqual(completedSummaries(events), ['did: Write the specification.', 'did: Code the change.', 'did: Test the change.']);
});

test('codex in a container and agy on the node report their results too', { timeout: 120_000 }, async () => {
  const { item, events } = await runWorkItem(spec + `      to: implement
    implement:
      worker: coder
      prompt: Implement the specification.
      to: review
    review:
      worker: reviewer
      prompt: Review the specification.
      to: end
`, { workers: { coder: 'codex', reviewer: 'agy' } });
  assert.equal(item.state, 'done', JSON.stringify(events.slice(-4)));
  assert.deepEqual(completedSummaries(events),
    ['did: Write the specification.', 'codex did: Implement the specification.', 'agy did: Review the specification.']);
});
