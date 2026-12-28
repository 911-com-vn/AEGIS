import test from 'node:test';
import assert from 'node:assert/strict';
import { createSandboxProviderRegistry } from '../sandbox_provider.mjs';
import { classifyProbeFailure, runAdapterPreflightProbe } from '../adapter_probe.mjs';

test('SandboxProviderRegistry qualifies built-in cloud and local sandbox capabilities', () => {
  const reg = createSandboxProviderRegistry();
  assert.ok(reg.list().length >= 5);
  assert.equal(reg.qualifies('daytona', { remote: true, supportsDuplexBridge: true }).ok, true);
  const modalDuplex = reg.qualifies('modal', { supportsDuplexBridge: true });
  assert.equal(modalDuplex.ok, false);
  assert.deepEqual(modalDuplex.missing, ['supportsDuplexBridge']);
});

test('Adapter pre-flight probe separates non-retryable config errors from retryable env outages', async () => {
  assert.equal(classifyProbeFailure('spawn claude ENOENT').retryable, false);
  assert.equal(classifyProbeFailure('401 Unauthorized: missing API key').failureClass, 'config_missing_auth');
  assert.equal(classifyProbeFailure('connect ETIMEDOUT').retryable, true);
  assert.equal(classifyProbeFailure('connect ETIMEDOUT').failureClass, 'test_environment_unavailable');

  const ok = await runAdapterPreflightProbe({ nodeId: 'node_1', engine: 'claude', probeFn: async () => {} });
  assert.equal(ok.status, 'ok');

  const fail = await runAdapterPreflightProbe({
    nodeId: 'node_1',
    engine: 'codex',
    probeFn: async () => { throw new Error('spawn codex ENOENT'); },
  });
  assert.equal(fail.status, 'verifying');
  assert.equal(fail.retryable, false);
  assert.equal(fail.failure_class, 'config_missing_binary');
});
