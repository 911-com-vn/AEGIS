// tests/integration/preflight_test.mjs
//
// Dispatch-time preflight: fail BEFORE the runtime exists when an engine binary
// or the worker image is missing, instead of spawning and failing confusingly
// minutes later. Adopted from AO (ErrAgentBinaryNotFound before the runtime).
//
// The probes are injected, so this test never touches a real filesystem PATH
// or Docker - except hostBinaryResolver, which is exercised against a real
// temp PATH (it only stats files, it never spawns).
//
// Run: node --test tests/integration/preflight_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, writeFileSync, chmodSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { delimiter, join } from 'node:path';

import { preflightDispatch, hostBinaryResolver, createCachedImageProbe } from '../../node-daemon/preflight.mjs';
import { ENGINES } from '../../node-daemon/executors/engine_matrix.mjs';

const yesImage = () => true;
const noImage = () => false;
const anyBinary = () => "/bin/something";

test('every engine in the canonical table passes when its probe passes', () => {
  for (const engine of Object.keys(ENGINES)) {
    const plan = preflightDispatch(engine, { imagePresent: yesImage, resolveBin: anyBinary });
    assert.equal(plan.ok, true, engine + ' should pass when its probe is satisfied: ' + JSON.stringify(plan));
    assert.equal(plan.placement, ENGINES[engine].placement);
  }
});


test('API engines have nothing to gate', () => {
  const plan = preflightDispatch('deepseek');
  assert.equal(plan.ok, true, JSON.stringify(plan));
  assert.equal(plan.placement, 'api');
});

test('a host engine fails fast when its binary is missing', () => {
  const plan = preflightDispatch('agy', { resolveBin: () => null });
  assert.equal(plan.ok, false);
  assert.equal(plan.placement, 'host');
  assert.match(plan.error, /agy/);
  assert.match(plan.error, /not be resolved/);
});

test('a container engine fails fast when the image is missing', () => {
  const plan = preflightDispatch('claude', { imagePresent: noImage });
  assert.equal(plan.ok, false);
  assert.match(plan.error, /image/);
});

test('a container engine with no imagePresent probe is NOT silently allowed', () => {
  // The whole point: a probe that was never supplied must not become a pass.
  const plan = preflightDispatch('claude', {});
  assert.equal(plan.ok, false);
  assert.match(plan.error, /probe/);
});

test('AEGIS_PREFLIGHT_DISABLED skips everything', () => {
  const plan = preflightDispatch('claude', { env: { AEGIS_PREFLIGHT_DISABLED: '1' }, imagePresent: noImage });
  assert.equal(plan.ok, true);
  assert.equal(plan.skipped, true);
});

// --- hostBinaryResolver against a REAL temp PATH (no spawn) ---

test('hostBinaryResolver finds an executable, skips non-executable, null when absent', (t) => {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-preflight-'));
  writeFileSync(join(dir, 'claude'), '#!/bin/sh\n');
  chmodSync(join(dir, 'claude'), 0o755);
  writeFileSync(join(dir, 'not-exec'), 'data');
  t.after(() => rmSync(dir, { recursive: true, force: true }));

  const resolve = hostBinaryResolver({ PATH: dir + delimiter + '/usr/bin' });
  assert.equal(resolve('claude'), join(dir, 'claude'), 'executable found in first dir');
  if (process.platform !== 'win32') {
    assert.equal(resolve('not-exec'), null, 'non-executable must be skipped');
  }
  assert.equal(resolve('no-such-binary'), null);
});

test('createCachedImageProbe caches positive hits within TTL and never caches misses (R8)', () => {
  let nowMs = 1_000;
  let calls = 0;
  let present = false;
  const cached = createCachedImageProbe(() => {
    calls += 1;
    return present;
  }, { ttlMs: 60_000, now: () => nowMs });

  // Misses are never cached so a subsequent `docker pull` succeeds immediately.
  assert.equal(cached('company/aegis-worker:v2.0'), false);
  assert.equal(cached('company/aegis-worker:v2.0'), false);
  assert.equal(calls, 2);

  // Once present, 100 dispatches within TTL invoke the underlying probe only once.
  present = true;
  for (let i = 0; i < 100; i += 1) {
    assert.equal(cached('company/aegis-worker:v2.0'), true);
  }
  assert.equal(calls, 3);

  // After TTL expires, probe re-validates.
  nowMs += 60_001;
  assert.equal(cached('company/aegis-worker:v2.0'), true);
  assert.equal(calls, 4);
});

test('preflightDispatch uses host binary check for container engines when AEGIS_MICROVM_HOST_EXEC=1', () => {
  const okRes = preflightDispatch('claude', {
    env: { AEGIS_MICROVM_HOST_EXEC: '1' },
    resolveBin: (b) => (b === 'claude' ? '/usr/local/bin/claude' : null),
    imagePresent: () => { throw new Error('must not probe Docker image in microVM host-exec mode'); },
  });
  assert.equal(okRes.ok, true);
  assert.equal(okRes.placement, 'host');
  assert.equal(okRes.checks[0].kind, 'host_binary');

  const missRes = preflightDispatch('claude', {
    env: { AEGIS_MICROVM_HOST_EXEC: '1' },
    resolveBin: () => null,
    imagePresent: () => true,
  });
  assert.equal(missRes.ok, false);
  assert.equal(missRes.placement, 'host');
  assert.match(missRes.error, /needs "claude" on PATH/);
});
