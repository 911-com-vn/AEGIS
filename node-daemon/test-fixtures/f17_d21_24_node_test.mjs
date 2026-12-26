import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import {
  buildEscalatingStopSteps,
  buildGroupKillTargets,
  createRuntimeCircuitBreaker,
  decodeControlFrame,
  encodeControlFrame,
  withControlTimeout,
} from '../arch_p0_wave_k.mjs';
import {
  formatErrorChain,
  sanitizeSubagentId,
  selectPrunableVersions,
} from '../arch_p1_wave_m.mjs';
import {
  canRestartHelper,
  chunkLargeSecret,
  formatDaemonProcessTitle,
  selectRipgrepRuntime,
} from '../arch_p2_wave_n.mjs';
import { startHookEventTail } from '../hook_events.mjs';

// Production timers are unref'ed on purpose. Keep the loop alive while a test
// waits on one, or node cancels every test still pending.
import { before as keepBefore, after as keepAfter } from 'node:test';
let keepAlive;
keepBefore(() => { keepAlive = setInterval(() => {}, 1000); });
keepAfter(() => clearInterval(keepAlive));

test('Waves K-N node suite (#301-#400)', async () => {
  // #301 circuit breaker
  let now = 0;
  const cb = createRuntimeCircuitBreaker({ maxFailures: 2, cooldownMs: 100, now: () => now });
  assert.equal(cb.recordFailure(), false);
  assert.equal(cb.recordFailure(), true);
  assert.equal(cb.canAttempt(), false);
  now = 150;
  assert.equal(cb.canAttempt(), true);

  // #321 control frame
  const line = encodeControlFrame({ ok: true }).trim();
  assert.deepEqual(decodeControlFrame(line), { ok: true });
  assert.equal(decodeControlFrame('plain log'), null);

  // #331, #332, #400
  assert.equal(buildGroupKillTargets(123, 'win32')[0].cmd, 'taskkill');
  assert.equal(buildEscalatingStopSteps()[2].signal, 'SIGKILL');
  await assert.rejects(() => withControlTimeout(new Promise(() => {}), 20, 'op'), /timed out/);

  // #394 truncation/rotation-safe tail reader
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-tail-'));
  const file = path.join(dir, 'hooks.jsonl');
  fs.writeFileSync(file, '{"name":"a"}\n{"name":"b"}\n');
  const lines = [];
  const tail = startHookEventTail(file, { onLine: (l) => lines.push(l), pollMs: 25 });
  await new Promise((r) => setTimeout(r, 60));
  assert.equal(lines.length, 2);
  fs.writeFileSync(file, '{"name":"c"}\n'); // truncated shorter -> resets offset!
  await new Promise((r) => setTimeout(r, 60));
  tail.stop();
  assert.ok(lines.includes('{"name":"c"}'));
  fs.rmSync(dir, { recursive: true, force: true });

  // Wave M & N
  assert.deepEqual(selectPrunableVersions(['1', '2', '3', '4'], new Set(['4']), 1), ['1', '2']);
  assert.equal(formatErrorChain(new Error('outer', { cause: new Error('inner') })), 'outer <- inner');
  assert.equal(sanitizeSubagentId('a/b c'), 'a_b_c');
  assert.equal(formatDaemonProcessTitle('n1'), 'aegis-node:n1');
  assert.deepEqual(chunkLargeSecret('abcde', 2), ['ab', 'cd', 'e']);
  assert.equal(selectRipgrepRuntime('wsl', false), 'wsl-rg');
  assert.equal(canRestartHelper(4, 5), true);
  assert.equal(canRestartHelper(5, 5), false);
});
