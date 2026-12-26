// A node whose network drops for longer than the NATS library is willing to wait
// by default must come back, and must hear the cancels sent meanwhile.
//
// Needs nats-server (E2E_NATS_SERVER).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';
import { mkdtempSync, rmSync, writeFileSync } from 'node:fs';
import { connect as dial, createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createRequire } from 'node:module';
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

test('a node hears the cancels sent while it was disconnected', { timeout: 90_000 }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-nats-'));
  const port = await freePort();
  // A small disk, as on a CI machine: a node cannot reserve its own 20 GB stream
  // there and has to use the one the gateway made.
  const conf = join(dir, 'nats.conf');
  writeFileSync(conf, `listen: "127.0.0.1:${port}"\njetstream { store_dir: "${dir}", max_file_store: 1GB }\n`);
  const server = spawn(process.env.E2E_NATS_SERVER || 'nats-server', ['-c', conf], { stdio: 'ignore' });
  let gateway, node, proxy;
  t.after(async () => {
    // Connections first: they would wait for a stopped server.
    await node?.nc.close();
    await gateway?.close();
    proxy?.close();
    server.kill('SIGKILL');
    rmSync(dir, { recursive: true, force: true });
  });

  // The node's network: a proxy that can be cut.
  let up = true;
  const socks = new Set();
  proxy = createServer((a) => {
    if (!up) { a.destroy(); return; }
    const b = dial(port, '127.0.0.1');
    for (const s of [a, b]) { socks.add(s); s.on('error', () => {}); s.on('close', () => { a.destroy(); b.destroy(); socks.delete(s); }); }
    a.pipe(b).pipe(a);
  });
  await new Promise((resolve) => proxy.listen(0, '127.0.0.1', resolve));

  await until('NATS starts', async () => {
    gateway = await connect({ servers: `nats://127.0.0.1:${port}` }).catch(() => null);
    return gateway;
  }, 20_000);
  // As cmd/gateway/nats_consumer.go creates it.
  await (await jetstreamManager(gateway)).streams.add({ name: 'AEGIS_RUN_EVENTS', subjects: ['aegis.v1.*.run.>'], storage: 'file' });
  const heard = [];
  node = await createNatsClient({ url: `nats://127.0.0.1:${proxy.address().port}`, onCancel: (id) => heard.push(id) });
  // As the gateway sends it: a plain message, not a JetStream publish.
  const cancel = async (id) => { gateway.publish('aegis.v1.ws_1.run.cancel', id); await gateway.flush(); };

  await node.nc.flush();
  await cancel('run_live');
  await until('a cancel while connected', () => heard.includes('run_live'), 5_000);

  for (const [round, ms] of [[1, OUTAGE_MS], [2, 1_000]]) {
    up = false;
    for (const s of socks) s.destroy();
    await sleep(200);
    await cancel(`run_missed_${round}`);
    await sleep(ms);
    assert.ok(!heard.includes(`run_missed_${round}`));
    up = true;
    await until(`missed cancel ${round}`, () => heard.includes(`run_missed_${round}`), 15_000);
    await cancel(`run_after_${round}`);
    await until(`a cancel after reconnect ${round}`, () => heard.includes(`run_after_${round}`), 5_000);
  }
});
