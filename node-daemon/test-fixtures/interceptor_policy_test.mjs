import { test } from 'node:test';
import assert from 'node:assert/strict';
import { resolveHook, applyPolicy } from '../interceptors/registry.mjs';

test('resolveHook returns spec for allowlisted id', () => {
  const r = resolveHook({ id: 'block-secret', event: 'PreToolUse', hook: 'scan-secret' });
  assert.ok(r);
  assert.equal(r.command, 'scan-secret');
  assert.deepEqual(r.args, []);
});

test('resolveHook drops unknown id', () => {
  const r = resolveHook({ id: 'x', event: 'PreToolUse', hook: 'evil-command' });
  assert.equal(r, null);
});

test('applyPolicy filters unknown ids', () => {
  const policy = {
    version: 1,
    hooks: [
      { id: 'a', event: 'PreToolUse', hook: 'scan-secret' },
      { id: 'b', event: 'RunEnd', hook: 'not-allowlisted' },
    ],
  };
  const out = applyPolicy(policy);
  assert.equal(out.length, 1);
  assert.equal(out[0].id, 'a');
});

test('applyPolicy handles malformed policy', () => {
  assert.deepEqual(applyPolicy(null), []);
  assert.deepEqual(applyPolicy({}), []);
});
