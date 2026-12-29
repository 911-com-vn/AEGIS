// A node whose network drops for longer than the NATS library is willing to wait
// by default must come back, hear the cancels sent meanwhile, and report the runs
// that ended meanwhile.
//
// Needs nats-server (E2E_NATS_SERVER).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createRequire } from 'node:module';
import { startNetwork } from './network.mjs';
import { createNatsClient } from '../../node-daemon/nats_client.mjs';

// The NATS packages are installed for the node daemon, not for the repository.
const fromNode = createRequire(new URL('../../node-daemon/package.json', import.meta.url));
const { connect } = fromNode('@nats-io/transport-node');
const { jetstreamManager } = fromNode('@nats-io/jetstream');

const OUTAGE_MS = 26_000; // the library's default is 10 attempts, 2 s apart
const sleep = (ms) => new Promise((resolve) => setTimeout(resolve, ms));

async function until(what, fn, ms) {
  for (const end = Date.now() + ms; Date.now() < end; await sleep(100)) {
    if (await fn()) return;
  }
  assert.fail(`timed out: ${what}`);
}

async function freePort() {
  const s = createServer();
  await new Promise((resolve) => s.listen(0, '127.0.0.1', resolve));
  const { port } = s.address();
  await new Promise((resolve) => s.close(resolve));
  return port;
}

async function freeAddress() {
  const port = await freePort();
  return { port, url: `nats://127.0.0.1:${port}` };
}

/** A NATS server on port, as the gateway finds and prepares it. */
async function startNats(t, dir, { port, url }) {
  // A small disk, as on a CI machine: a node cannot reserve its own 20 GB stream
  // there and has to use the one the gateway made.
  const conf = join(dir, 'nats.conf');
  writeFileSync(conf, `listen: "127.0.0.1:${port}"\njetstream { store_dir: "${dir}", max_file_store: 1GB }\n`);
  const server = spawn(process.env.E2E_NATS_SERVER || 'nats-server', ['-c', conf], { stdio: 'ignore' });
  t.after(() => server.kill('SIGKILL'));
  let gateway;
  await until('NATS starts', async () => {
    gateway = await connect({ servers: url }).catch(() => null);
    return gateway;
  }, 20_000);
  // As cmd/gateway/nats_consumer.go creates it.
  await (await jetstreamManager(gateway)).streams.add({ name: 'AEGIS_RUN_EVENTS', subjects: ['aegis.v1.*.run.>'], storage: 'file' });
  return gateway;
}

function tempDir(t) {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-nats-'));
  t.after(() => rmSync(dir, { recursive: true, force: true }));
  return dir;
}

test('a node hears the cancels sent while it was disconnected', { timeout: 90_000 }, async (t) => {
  let gateway, node, network;
  // Connections first: they would wait for a stopped server.
  t.after(async () => { await node?.nc.close(); await gateway?.close(); network?.close(); });
  const address = await freeAddress();
  gateway = await startNats(t, tempDir(t), address);
  network = await startNetwork(address.port);
  const heard = [];
  node = await createNatsClient({ url: `nats://127.0.0.1:${network.port}`, onCancel: (id) => heard.push(id) });
  // As the gateway sends it: a plain message, not a JetStream publish.
  const cancel = async (id) => { gateway.publish('aegis.v1.ws_1.run.cancel', id); await gateway.flush(); };

  await node.nc.flush();
  await cancel('run_live');
  await until('a cancel while connected', () => heard.includes('run_live'), 5_000);

  for (const [round, ms] of [[1, OUTAGE_MS], [2, 1_000]]) {
    network.cut();
    await sleep(200);
    await cancel(`run_missed_${round}`);
    await sleep(ms);
    assert.ok(!heard.includes(`run_missed_${round}`));
    network.restore();
    await until(`missed cancel ${round}`, () => heard.includes(`run_missed_${round}`), 15_000);
    await cancel(`run_after_${round}`);
    await until(`a cancel after reconnect ${round}`, () => heard.includes(`run_after_${round}`), 5_000);
  }
});

test('a daemon started before NATS connects, and reports a run that ended during an outage', { timeout: 90_000 }, async (t) => {
  const dir = tempDir(t);
  let gateway, network, daemon;
  t.after(async () => { daemon?.kill('SIGKILL'); await gateway?.close(); network?.close(); });
  const address = await freeAddress();
  network = await startNetwork(address.port);

  // An agent that waits, once started, until the test lets it finish.
  const bin = join(dir, 'bin');
  mkdirSync(bin);
  writeFileSync(join(bin, 'agy'), `#!/bin/sh
[ "$1" = models ] && exit 0
echo before
touch "${dir}/started"
while [ ! -e "${dir}/finish" ]; do sleep 0.1; done
echo after
`, { mode: 0o755 });
  mkdirSync(join(dir, 'workspace'));
  let log = '';
  daemon = spawn(process.execPath, [join(import.meta.dirname, '../../node-daemon/daemon.mjs'), '--node-id=node_1',
    '--gateway-url=ws://127.0.0.1:1', `--workspace-mount=${join(dir, 'workspace')}:/app/workspaces`], {
    env: { PATH: `${bin}:${process.env.PATH}`, HOME: dir, AEGIS_NATS_URL: `nats://127.0.0.1:${network.port}`, AEGIS_AGENT_SESSIONS: join(dir, 'sessions') },
  });
  for (const out of [daemon.stdout, daemon.stderr]) out.on('data', (d) => { log += d; });
  t.after(() => { if (!t.passed) console.log(log); });

  await until('a failed first attempt', () => log.includes('cannot use NATS yet'), 15_000);
  gateway = await startNats(t, dir, address);
  await until('the daemon connects', () => log.includes('NATS connected'), 20_000);

  const events = [];
  gateway.subscribe('aegis.v1.ws_1.run.node_1.run_1.*', { callback: (_err, m) => { if (!m.subject.endsWith('.dispatch')) events.push(m.json()); } });
  gateway.publish('aegis.v1.ws_1.run.node_1.run_1.dispatch', JSON.stringify({ workspace_id: 'ws_1', run_id: 'run_1', task_id: 'tsk_1', engine: 'agy', prompt: 'hi' }));
  await until('the agent starts', () => existsSync(join(dir, 'started')) && events.length > 0, 20_000);

  network.cut();
  await sleep(300);
  writeFileSync(join(dir, 'finish'), '');
  await until('the agent ends', () => /run run_1 (completed|failed)/.test(log), 20_000);
  assert.ok(!events.some((e) => e.type === 'completed'));
  network.restore();

  await until('the end of the run', () => events.some((e) => e.type === 'completed'), 20_000);
  const seqs = events.map((e) => e.seq);
  assert.deepEqual(seqs, seqs.map((_, i) => i + 1), 'every event once, in order');
  assert.equal(events.at(-1).type, 'completed');
});

test('an interrupt stops the agent, is confirmed, and is not reported as success', { timeout: 60_000 }, async (t) => {
  const dir = tempDir(t);
  let gateway, daemon;
  t.after(async () => { daemon?.kill('SIGKILL'); await gateway?.close(); });
  const address = await freeAddress();
  gateway = await startNats(t, dir, address);
  const bin = join(dir, 'bin');
  mkdirSync(bin);
  writeFileSync(join(bin, 'agy'), '#!/bin/sh\n[ "$1" = models ] && exit 0\necho working\nsleep 50\n', { mode: 0o755 });
  mkdirSync(join(dir, 'workspace'));
  let log = '';
  daemon = spawn(process.execPath, [join(import.meta.dirname, '../../node-daemon/daemon.mjs'), '--node-id=node_1',
    '--gateway-url=ws://127.0.0.1:1', `--workspace-mount=${join(dir, 'workspace')}:/app/workspaces`], {
    env: { PATH: `${bin}:${process.env.PATH}`, HOME: dir, AEGIS_NATS_URL: address.url, AEGIS_AGENT_SESSIONS: join(dir, 'sessions') },
  });
  for (const out of [daemon.stdout, daemon.stderr]) out.on('data', (d) => { log += d; });
  t.after(() => { if (!t.passed) console.log(log); });
  await until('the daemon connects', () => log.includes('NATS connected'), 20_000);

  const events = [];
  gateway.subscribe('aegis.v1.ws_1.run.node_1.run_1.*', { callback: (_err, m) => { if (!m.subject.endsWith('.dispatch')) events.push(m.json()); } });
  gateway.publish('aegis.v1.ws_1.run.node_1.run_1.dispatch', JSON.stringify({ workspace_id: 'ws_1', run_id: 'run_1', task_id: 'tsk_1', engine: 'agy', prompt: 'hi' }));
  await until('the agent works', () => events.some((e) => JSON.stringify(e).includes('working')), 20_000);

  // As internal/router/approve.go sends it.
  const answers = [];
  gateway.subscribe('_INBOX.test', { callback: (_err, m) => answers.push(m.string()) });
  const interrupt = (id) => gateway.publish('aegis.v1.ws_1.run.interrupt', JSON.stringify({ interrupt: id, reply_to: '_INBOX.test' }));
  interrupt('run_elsewhere');
  interrupt('run_1');
  await until('the end of the run', () => events.some((e) => ['completed', 'failed'].includes(e.type)), 20_000);
  assert.deepEqual(answers, ['interrupted'], 'only the node holding the run answers');
  assert.equal(events.at(-1).type, 'failed');
  assert.equal(events.at(-1).error, 'interrupted');
});

test('no event of a run carries a secret of the node', { timeout: 60_000 }, async (t) => {
  const dir = tempDir(t);
  let gateway, daemon;
  t.after(async () => { daemon?.kill('SIGKILL'); await gateway?.close(); });
  const address = await freeAddress();
  gateway = await startNats(t, dir, address);
  mkdirSync(join(dir, 'workspace'));
  const secret = 'sk-e2e-0123456789abcdef';
  let log = '';
  daemon = spawn(process.execPath, [join(import.meta.dirname, '../../node-daemon/daemon.mjs'), '--node-id=node_1',
    '--gateway-url=ws://127.0.0.1:1', `--workspace-mount=${join(dir, 'workspace')}:/app/workspaces`], {
    env: {
      PATH: process.env.PATH, HOME: dir, AEGIS_NATS_URL: address.url, AEGIS_AGENT_SESSIONS: join(dir, 'sessions'),
      SOME_API_KEY: secret, ODD_PASSWORD: 'COMPLETED',
      AEGIS_MOCK_SCRIPT: JSON.stringify([
        { type: 'run.output.delta', text: `it is ${secret.slice(0, 9)}` },
        { type: 'run.output.delta', text: `${secret.slice(9)}, and that is all` },
        { type: 'run.output.chunk', content: { type: 'resource', text: secret } },
        { type: 'run.tool.invoked', tool_name: 'bash', command: `curl -H ${secret}`, input: { [secret]: secret } },
        { type: 'run.note', kind: 'plan', detail: secret, steps: [{ title: secret }] },
        { type: 'run.question.asked', question: `Is ${secret} right?` },
        { line: `KEY=${secret}` },
        { type: 'run.output.delta', text: 'the end is s' },
      ]),
    },
  });
  for (const out of [daemon.stdout, daemon.stderr]) out.on('data', (d) => { log += d; });
  t.after(() => { if (!t.passed) console.log(log); });
  await until('the daemon connects', () => log.includes('NATS connected'), 20_000);

  const events = [];
  gateway.subscribe('aegis.v1.ws_1.run.node_1.run_1.*', { callback: (_err, m) => { if (!m.subject.endsWith('.dispatch')) events.push(m.json()); } });
  // The tool, note and question events have more parts in their subject.
  gateway.subscribe('aegis.v1.ws_1.run.node_1.run_1.*.>', { callback: (_err, m) => events.push(m.json()) });
  gateway.publish('aegis.v1.ws_1.run.node_1.run_1.dispatch', JSON.stringify({ workspace_id: 'ws_1', run_id: 'run_1', task_id: 'tsk_1', engine: 'mock', prompt: 'hi' }));
  await until('the end of the run', () => events.some((e) => e.type === 'completed'), 20_000);

  assert.deepEqual(events.filter((e) => JSON.stringify(e).includes(secret)), []);
  const said = events.filter((e) => e.type === 'run.output.delta').map((e) => e.text).join('');
  assert.equal(said, 'it is [REDACTED:SOME_API_KEY], and that is allthe end is s');
  assert.equal(events.at(-1).status, 'COMPLETED');
  assert.deepEqual(events.map((e) => e.seq), events.map((_, i) => i + 1));
});
