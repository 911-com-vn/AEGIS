import test from 'node:test';
import assert from 'node:assert/strict';
import { isBlockedRuntimeVersion, meetsMinimumRuntimeVersion } from '../runtime_blocklist.mjs';
import { scrubAgyEnvironment } from '../agy_env_sanitizer.mjs';
import { inferRepoToolRequirements } from '../preflight.mjs';
import { createAckBatcher } from '../ack_batch.mjs';
import { classifySilenceEpisode } from '../watchdog.mjs';
import { resolveACPPreset } from '../executors/acp_flavors.mjs';

// Production timers are unref'ed on purpose. Keep the loop alive while a test
// waits on one, or node cancels every test still pending.
import { before as keepBefore, after as keepAfter } from 'node:test';
let keepAlive;
keepBefore(() => { keepAlive = setInterval(() => {}, 1000); });
keepAfter(() => clearInterval(keepAlive));

test('F17-Δ6 #1/#2: populated blocklist and ACP minimum version floors', () => {
  assert.equal(isBlockedRuntimeVersion('opencode', '2.3.1'), true);
  assert.equal(isBlockedRuntimeVersion('mistral', '3.1.5'), true);
  assert.equal(isBlockedRuntimeVersion('opencode', '2.5.1'), false);

  assert.equal(meetsMinimumRuntimeVersion('agy', '1.6.3').ok, true);
  assert.equal(meetsMinimumRuntimeVersion('agy', '1.3.3').ok, false);
  assert.equal(meetsMinimumRuntimeVersion('opencode', '1.18.30').ok, false);
  assert.equal(meetsMinimumRuntimeVersion('opencode', '2.0.14').ok, true);
  assert.equal(meetsMinimumRuntimeVersion('cursor', '2.0.13').ok, true);
  assert.equal(meetsMinimumRuntimeVersion('cursor', '2026.10.20').ok, false);
});

test('F17-Δ6 #3: antigravity preset uses --stdio and --disable-telemetry', () => {
  const preset = resolveACPPreset('antigravity');
  assert.equal(preset.command, 'agy');
  assert.deepEqual(preset.args, ['acp', '--stdio', '--disable-telemetry']);
});

test('F17-Δ6 #4: scrubAgyEnvironment removes leaked auth, crashpad, and dup Windows updater case', () => {
  const { env, removed } = scrubAgyEnvironment(
    {
      PATH: 'C:\\bin',
      agy_cli_disable_auto_update: '1',
      AGY_CLI_DISABLE_AUTO_UPDATE: '1',
      GEMINI_API_KEY: 'leak',
      GOOGLE_CLOUD_PROJECT: 'proj',
      CHROME_CRASHPAD_PIPE_NAME: 'pipe',
    },
    { platform: 'win32' },
  );
  assert.equal(env.AGY_CLI_DISABLE_AUTO_UPDATE, '1');
  assert.equal(env.agy_cli_disable_auto_update, undefined);
  assert.equal(env.GEMINI_API_KEY, undefined);
  assert.equal(env.GOOGLE_CLOUD_PROJECT, undefined);
  assert.equal(env.CHROME_CRASHPAD_PIPE_NAME, undefined);
  assert.equal(removed.length, 4);
});

test('F17-Δ6 #31: ack_batch coalesces concurrent acks into one batch RPC', async () => {
  const calls = [];
  const batcher = createAckBatcher({
    batchWindowMs: 10,
    sendBatch: async (items) => { calls.push(items); return { ok: true }; },
  });
  await Promise.all([batcher.ack('a'), batcher.ack('b'), batcher.ack('c')]);
  assert.equal(calls.length, 1);
  assert.deepEqual(calls[0], ['a', 'b', 'c']);
});

test('F17-Δ6 #32: watchdog ignores OS suspend and escalates stall->hang', () => {
  const slept = classifySilenceEpisode({
    startedAt: 1000,
    now: 900_000,
    timeoutMs: 600_000,
    powerEvents: [{ event: 'suspend', observedAt: 5000 }],
  });
  assert.equal(slept.tier, 'sleep_ignored');
  assert.equal(slept.action, 'ignore');

  const stall = classifySilenceEpisode({ startedAt: 1000, now: 300_000, timeoutMs: 600_000 });
  assert.equal(stall.tier, 'stall');
  const hang = classifySilenceEpisode({ startedAt: 1000, now: 700_000, timeoutMs: 600_000 });
  assert.equal(hang.tier, 'hang');
  assert.equal(hang.action, 'restart');
});

test('F17-Δ6 #81: inferRepoToolRequirements detects tools from manifests', () => {
  const files = new Set(['package.json', 'pnpm-lock.yaml', 'go.mod', 'Cargo.toml', 'uv.lock']);
  const reqs = inferRepoToolRequirements((f) => files.has(f), 'linux');
  const cmds = reqs.map((r) => r.command);
  assert.deepEqual(cmds, ['node', 'pnpm', 'cargo', 'go', 'uv']);
});
