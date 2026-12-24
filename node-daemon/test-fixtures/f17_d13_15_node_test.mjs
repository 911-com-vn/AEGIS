import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createCoalescedPass } from '../coalesced_passes.mjs';
import { writeAtomicJson } from '../atomic_json.mjs';
import { detectCaptchaChallenge } from '../captcha_guard.mjs';
import { isExactOriginMatch } from '../origin_guard.mjs';
import { acquireInstanceLock } from '../instance_lock.mjs';
import { createLifecycleGate } from '../lifecycle_gate.mjs';
import { sampleMachineMetrics } from '../machine_metrics.mjs';
import { extractAgyTurnUsage } from '../agy_turn_usage.mjs';
import { checkCliUpdateAvailable } from '../cli_update_check.mjs';
import { isPathInsideWorkspace } from '../workspace_sandbox_guard.mjs';
import { isBlockedBrowserShortcut, canRecordSession, verifySshHostKey, planRollingUpdateBatches } from '../system_guards_wave_d.mjs';
import { shouldSendScreencastFrame, isPageSettled, shouldRespawnRenderer, shouldKeepAwake, warnIfCursorHeadlessMcpDisabled, isDisallowedSyncFsCall } from '../system_wave_e.mjs';

test('Waves C-E node suite (#154-#198)', async () => {
  let runs = 0;
  const pass = createCoalescedPass(async () => { runs += 1; await new Promise((r) => setTimeout(r, 15)); });
  await Promise.all([pass.trigger(), pass.trigger(), pass.trigger()]);
  assert.equal(runs, 2);

  const dir = mkdtempSync(join(tmpdir(), 'aegis-wce-'));
  try {
    writeAtomicJson(join(dir, 'a.json'), { ok: true });
    const l1 = acquireInstanceLock(join(dir, 'n1.lock'), { pid: process.pid, nodeId: 'n1' });
    assert.equal(l1.ok, true);
    l1.release();
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }

  assert.equal(detectCaptchaChallenge({ bodyText: 'Please verify you are human' }).blocked, true);
  assert.equal(isExactOriginMatch('https://app.example.com', 'https://evil.example.com/x'), false);
  assert.equal(isExactOriginMatch('https://app.example.com', 'https://app.example.com/x'), true);

  const gate = createLifecycleGate();
  assert.equal(gate.canAccept(), true);
  gate.beginDrain();
  assert.equal(gate.canAccept(), false);

  assert.ok(sampleMachineMetrics().totalBytes > 0);
  assert.equal(extractAgyTurnUsage({ antigravity: { turnUsage: { inputTokens: 42 } } }).inputTokens, 42);
  assert.equal(checkCliUpdateAvailable({ engine: 'agy', currentVersion: '1.5.5', latestVersion: '1.6.3' }).updateAvailable, true);
  assert.equal(isPathInsideWorkspace('/ws', '/ws/src/a.go'), true);
  assert.equal(isPathInsideWorkspace('/ws', '/etc/passwd'), false);

  assert.equal(isBlockedBrowserShortcut('Ctrl+W'), true);
  assert.equal(canRecordSession({ granted: true, explicitScope: 'tab' }), true);
  assert.equal(verifySshHostKey({ h: 'fp1' }, 'h', 'fp2').ok, false);
  assert.deepEqual(planRollingUpdateBatches(['a', 'b', 'c'], 2), [['a', 'b'], ['c']]);

  assert.equal(shouldSendScreencastFrame(0, 1000, 2), true);
  assert.equal(isPageSettled({ pendingRequests: 0, quietMs: 400 }), true);
  assert.equal(shouldRespawnRenderer(1, 3), true);
  assert.equal(shouldKeepAwake(0), false);
  assert.equal(warnIfCursorHeadlessMcpDisabled({ engine: 'cursor', headless: true, mcpCount: 1 }), 'cursor_headless_mcp_disabled');
  assert.equal(isDisallowedSyncFsCall('fs.readFileSync'), true);
});
