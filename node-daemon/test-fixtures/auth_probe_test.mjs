// F-learnings Task 9: auth-probe classification contract. The classifier is
// pure, so these run without spawning anything real.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { AUTH_PROBES, classifyClaude, classifyCodex, hasAuthProbe, probeAuthStatus } from '../auth_probe.mjs';
import { ENGINES } from '../executors/engine_matrix.mjs';

test('classifyClaude reads the JSON, never the exit code', () => {
  assert.equal(classifyClaude('{"loggedIn":true}').status, 'authenticated');
  assert.equal(classifyClaude('{"loggedIn":false}').status, 'unauthenticated');
  assert.equal(classifyClaude('command not found').status, 'unknown');
  assert.equal(classifyClaude('').status, 'unknown');
});

test('classifyCodex reads both streams, matches not-logged-in first', () => {
  assert.equal(classifyCodex('Not logged in').status, 'unauthenticated');
  assert.equal(classifyCodex('Logged in using API key').status, 'authenticated');
  assert.equal(classifyCodex('').status, 'unknown');
});

test('probeAuthStatus with an injected runner honours the contract', async () => {
  const ok = await probeAuthStatus('claude', { run: () => ({ stdout: '{"loggedIn":true}', stderr: '', status: 0 }) });
  assert.equal(ok.status, 'authenticated');
  const out = await probeAuthStatus('codex', { run: () => ({ stdout: '', stderr: 'Not logged in using key', status: 1 }) });
  assert.equal(out.status, 'unauthenticated');
  const timeout = await probeAuthStatus('claude', { run: () => ({ stdout: '', stderr: '', signal: 'SIGTERM' }) });
  assert.equal(timeout.status, 'unknown');
  const enoent = await probeAuthStatus('claude', { run: () => ({ error: { code: 'ENOENT' } }) });
  assert.equal(enoent.status, 'unknown');
  assert.match(enoent.detail, /ENOENT/);
});

test('engines without a probe return unknown and never throw', async () => {
  for (const engine of Object.keys(ENGINES)) {
    assert.ok(AUTH_PROBES[engine], 'AUTH_PROBES missing engine ' + engine);
    const p = await probeAuthStatus(engine, { run: () => ({ stdout: '', stderr: '' }) });
    assert.ok(['authenticated', 'unauthenticated', 'unknown'].includes(p.status));
  }
  assert.equal(hasAuthProbe('deepseek'), false);
  assert.equal(hasAuthProbe('mock'), false);
});
