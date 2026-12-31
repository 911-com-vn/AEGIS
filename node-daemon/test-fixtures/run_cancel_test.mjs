import test from 'node:test';
import assert from 'node:assert/strict';
import { createRunCancelRegistry } from '../run_cancel.mjs';
import { runWithRecovery } from '../run_recovery.mjs';
import { INTERRUPT_AGENT_SCRIPT, interruptContainer, stopContainer } from '../container.mjs';
import { execFile, spawn } from 'node:child_process';
import { runCodingAgent } from '../executors/coding_agent.mjs';
import { mkdtempSync, readdirSync, readFileSync, writeFileSync, chmodSync, statSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, delimiter } from 'node:path';

const tick = () => new Promise((r) => setTimeout(r, 0));

test('cancel stops the run once and only that run', async () => {
  const reg = createRunCancelRegistry();
  const stops = [];
  const a = reg.begin('run_a');
  const b = reg.begin('run_b');
  a.onStop(() => stops.push('a'));
  b.onStop(() => stops.push('b'));
  assert.equal(reg.cancel('run_a'), 'stopping');
  assert.equal(reg.cancel('run_a'), 'already');
  await tick();
  assert.deepEqual(stops, ['a']);
  assert.equal(a.cancelled, true);
  assert.equal(b.cancelled, false);
});

test('a cancel that lands before the process exists stops it as soon as it does', async () => {
  const reg = createRunCancelRegistry();
  const run = reg.begin('run_a');
  reg.cancel('run_a');
  let stopped = false;
  run.onStop(() => { stopped = true; });
  await tick();
  assert.equal(stopped, true);
});

test('a cancel that arrives before the dispatch is remembered, then expires', () => {
  let now = 0;
  const reg = createRunCancelRegistry({ ttlMs: 100, now: () => now });
  assert.equal(reg.cancel('run_early'), 'unknown');
  assert.equal(reg.begin('run_early').cancelled, true);
  reg.cancel('run_old');
  now = 101;
  assert.equal(reg.begin('run_old').cancelled, false);
});

test('early cancels are bounded and malformed ids are ignored', () => {
  const reg = createRunCancelRegistry({ maxEarly: 2 });
  for (const id of ['run_1', 'run_2', 'run_3']) reg.cancel(id);
  assert.equal(reg.begin('run_1').cancelled, false);
  assert.equal(reg.begin('run_3').cancelled, true);
  assert.equal(reg.cancel('*'), 'invalid');
  assert.equal(reg.cancel(''), 'invalid');
});

test('a cancelled container run is not retried even though its exit looks like an infra fault', async () => {
  let cancelled = false;
  let attempts = 0;
  const res = await runWithRecovery({
    attempt: async () => { attempts += 1; cancelled = true; return { code: 137, sawOutput: false }; },
    sleep: async () => {},
    isCancelled: () => cancelled,
  });
  assert.equal(attempts, 1);
  assert.equal(res.ok, false);
  assert.equal(res.reason, 'cancelled');
});

test('a cancel during the retry backoff prevents the next attempt', async () => {
  let cancelled = false;
  let attempts = 0;
  const res = await runWithRecovery({
    attempt: async () => { attempts += 1; return { code: 137, sawOutput: false }; },
    sleep: async () => { cancelled = true; },
    isCancelled: () => cancelled,
  });
  assert.equal(attempts, 1);
  assert.equal(res.reason, 'cancelled');
});

test('stopContainer retries until docker has created the container', async () => {
  const calls = [];
  const ok = await stopContainer('aegis-run_a-a1', {
    isAlive: () => true,
    sleep: async () => {},
    docker: async (args) => { calls.push(args); return { ok: calls.length === 3 }; },
  });
  assert.equal(ok, true);
  assert.equal(calls.length, 3);
  assert.deepEqual(calls[0], ['stop', '-t', '5', 'aegis-run_a-a1']);
});

test('stopContainer falls back to rm -f and reports failure honestly', async () => {
  const calls = [];
  const ok = await stopContainer('c', {
    isAlive: () => true, attempts: 2, sleep: async () => {},
    docker: async (args) => { calls.push(args[0]); return { ok: false }; },
  });
  assert.equal(ok, false);
  assert.deepEqual(calls, ['stop', 'stop', 'rm']);
});

test('stopping a host CLI also kills a child that ignores SIGTERM', { skip: process.platform === 'win32' }, async () => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-cancel-'));
  const bin = join(dir, 'agy');
  const beat = join(dir, 'beat');
  writeFileSync(bin, `#!/bin/sh\n(trap "" TERM; echo ready; while :; do echo x >> ${beat}; sleep 0.05; done) &\nwait\n`);
  chmodSync(bin, 0o755);
  const oldPath = process.env.PATH;
  process.env.PATH = dir + delimiter + oldPath;
  let child;
  try {
    let ready;
    let exited;
    const started = new Promise((r) => { ready = r; });
    const done = new Promise((r) => { exited = r; });
    child = runCodingAgent('agy', 'x', (e) => {
      if (e.kind === 'stdout') ready();
      if (e.kind === 'eof') exited();
    }, { stopGraceMs: 200 });
    // Keep the loop alive: the SIGKILL timer is unref'd, as in the daemon.
    const keep = setInterval(() => {}, 50);
    await started;
    child.stop();
    await done;
    await new Promise((r) => setTimeout(r, 500));
    const size = statSync(beat).size;
    await new Promise((r) => setTimeout(r, 300));
    clearInterval(keep);
    assert.equal(statSync(beat).size, size, 'the child must have stopped working');
  } finally {
    process.env.PATH = oldPath;
    if (child) { try { process.kill(-child.pid, 'SIGKILL'); } catch { /* gone */ } }
  }
});

test('an interrupt succeeds only when it reached the agent', async () => {
  const reg = createRunCancelRegistry();
  assert.equal(await reg.interrupt('run_a'), 'unknown');
  const run = reg.begin('run_a');
  assert.equal(await reg.interrupt('run_a'), 'not_interruptible');
  run.onInterrupt(() => false);
  assert.equal(await reg.interrupt('run_a'), 'not_interruptible');
  run.onInterrupt(() => { throw new Error('gone'); });
  assert.equal(await reg.interrupt('run_a'), 'not_interruptible');
  assert.equal(run.interrupted, false);
  run.onInterrupt(async () => { assert.equal(run.interrupted, true); return true; });
  assert.equal(await reg.interrupt('run_a'), 'interrupted');
  assert.equal(run.interrupted, true);
  assert.equal(run.cancelled, false);
});

test('an interrupted container is not started again', async () => {
  const reg = createRunCancelRegistry();
  const run = reg.begin('run_a');
  run.onInterrupt(() => true);
  let attempts = 0;
  await runWithRecovery({
    policy: { maxAttempts: 3, baseDelayMs: 1 },
    isCancelled: () => run.cancelled || run.interrupted,
    attempt: async () => { attempts += 1; await reg.interrupt('run_a'); return { code: 137, signal: null, sawOutput: false }; },
  });
  assert.equal(attempts, 1);
});

test('interruptContainer runs the script inside the container', async () => {
  const calls = [];
  assert.equal(await interruptContainer('aegis-run_a-a1', { docker: async (a) => { calls.push(a); return { ok: true }; } }), true);
  assert.deepEqual(calls, [['exec', 'aegis-run_a-a1', 'node', '-e', INTERRUPT_AGENT_SCRIPT]]);
  assert.equal(await interruptContainer('x', { docker: async () => ({ ok: false }) }), false);
});

function hasOuterAgentRun() {
  if (process.platform !== 'linux') return false;
  if (process.env.AEGIS_ENGINE && process.env.AEGIS_WORKDIR) return true;
  try {
    for (const d of readdirSync('/proc')) {
      if (!/^[0-9]+$/.test(d)) continue;
      try {
        const script = readFileSync(`/proc/${d}/cmdline`, 'utf8').split('\0')[1] || '';
        if (script.endsWith('/agent-run.mjs')) return true;
      } catch { /* vanished */ }
    }
  } catch { /* no /proc */ }
  return false;
}

test('the container script interrupts the agent started by agent-run', { skip: process.platform !== 'linux' || hasOuterAgentRun() }, async (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-int-'));
  writeFileSync(join(dir, 'agy'), '#!/bin/sh\necho working\nexec sleep 30\n');
  chmodSync(join(dir, 'agy'), 0o755);
  const script = () => new Promise((r) => execFile(process.execPath, ['-e', INTERRUPT_AGENT_SCRIPT], (e) => r(e?.code ?? 0)));
  const run = spawn(process.execPath, [join(import.meta.dirname, '../agent-run.mjs')], {
    env: { PATH: dir + delimiter + process.env.PATH, HOME: dir, AEGIS_ENGINE: 'agy', AEGIS_PROMPT: 'hi', AEGIS_WORKDIR: dir },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  t.after(() => run.kill('SIGKILL'));
  let out = '';
  run.stderr.on('data', (d) => { out += d; });
  const exited = new Promise((r) => run.on('exit', r));
  await new Promise((r, reject) => { run.stdout.on('data', r); run.on('exit', () => reject(new Error(out))); });
  assert.equal(await script(), 0);
  await exited;
  assert.equal(await script(), 3, 'nothing left to interrupt');
});
