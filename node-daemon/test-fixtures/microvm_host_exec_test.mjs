import test from 'node:test';
import assert from 'node:assert/strict';
import { isMicroVMHostExec, runsInContainer, shouldUseContainer } from '../executors/engine_matrix.mjs';

test('shouldUseContainer preserves fail-closed Docker isolation by default', () => {
  assert.equal(isMicroVMHostExec({}), false);
  assert.equal(isMicroVMHostExec({ AEGIS_MICROVM_HOST_EXEC: '0' }), false);
  assert.equal(runsInContainer('claude'), true);
  assert.equal(runsInContainer('codex'), true);
  assert.equal(shouldUseContainer('claude', {}), true);
  assert.equal(shouldUseContainer('codex', {}), true);
  assert.equal(shouldUseContainer('agy', {}), false);
});

test('shouldUseContainer allows direct execution inside Firecracker when AEGIS_MICROVM_HOST_EXEC=1', () => {
  const env = { AEGIS_MICROVM_HOST_EXEC: '1' };
  assert.equal(isMicroVMHostExec(env), true);
  // Canonical matrix placement remains unchanged
  assert.equal(runsInContainer('claude'), true);
  assert.equal(runsInContainer('codex'), true);
  // Effective container wrapper is bypassed inside Firecracker microVM
  assert.equal(shouldUseContainer('claude', env), false);
  assert.equal(shouldUseContainer('codex', env), false);
});
