import test from 'node:test';
import assert from 'node:assert/strict';
import { parseAgyTranscriptRetries } from '../agy_retry_observer.mjs';
import { shouldDeferDoneForSubagent } from '../executors/subagent_tracker.mjs';
import { normalizeToolInput, normalizeToolOutput } from '../executors/tool_field_normalizer.mjs';
import { detectAccountDrift } from '../account_drift.mjs';
import { createBackpressureQueue } from '../stream_backpressure.mjs';
import { reconcileSwarmChildren } from '../swarm_kill.mjs';
import { applyHostMallocTunables, stripHostMallocTunablesForChild } from '../host_malloc_tunables.mjs';
import { createEventLoopDelayProbe } from '../event_loop_probe.mjs';
import { selectWindowsDpapiBackend } from '../dpapi_helper.mjs';
import { createWorktreeTrustStore } from '../worktree_trust.mjs';

test('F17-Δ7 node suite (#5, #6, #9, #20, #28, #29, #35, #36, #42, #48)', () => {
  const retries = parseAgyTranscriptRetries('{"message":"API error (attempt 2): 503 overloaded"}\nnot-json\n{"message":"normal"}');
  assert.equal(retries.length, 1);
  assert.equal(retries[0].attempt, 2);

  assert.equal(shouldDeferDoneForSubagent({ engine: 'agy', activeBackgroundCount: 1, elapsedSinceDoneMs: 500 }).defer, true);
  assert.equal(shouldDeferDoneForSubagent({ engine: 'agy', activeBackgroundCount: 1, elapsedSinceDoneMs: 2500 }).defer, false);

  assert.equal(normalizeToolInput({ CommandLine: 'ls', WorkingDirectory: '/tmp' }).command, 'ls');
  assert.equal(normalizeToolOutput({ combinedOutput: 'ok', exit_code: 0 }).exitCode, 0);

  assert.equal(detectAccountDrift({ email: 'a@x.com' }, { email: 'b@x.com' }).drifted, true);
  assert.equal(detectAccountDrift({ email: 'A@x.com' }, { email: 'a@x.com' }).drifted, false);

  const bq = createBackpressureQueue({ maxItems: 2, maxBytes: 100 });
  bq.push('one'); bq.push('two'); bq.push('three');
  assert.equal(bq.stats().dropped, 1);
  assert.deepEqual(bq.drain(), ['two', 'three']);

  const killed = [];
  const rec = reconcileSwarmChildren({
    trackedPids: [10, 20, -1],
    aliveFn: (p) => p === 10,
    killFn: (p) => killed.push(p),
  });
  assert.deepEqual(rec.killed, [10]);
  assert.deepEqual(killed, [10]);

  const tuned = applyHostMallocTunables({ PATH: '/bin' });
  assert.ok(tuned.GLIBC_TUNABLES);
  assert.equal(stripHostMallocTunablesForChild(tuned).GLIBC_TUNABLES, undefined);

  let fakeNow = 1000;
  const probe = createEventLoopDelayProbe({ warnThresholdMs: 200, now: () => fakeNow });
  fakeNow = 1450;
  assert.equal(probe.sample(100).stalled, true);

  assert.equal(selectWindowsDpapiBackend({ hasNativeAddon: false, languageMode: 'ConstrainedLanguage' }).ok, false);
  assert.equal(selectWindowsDpapiBackend({ hasNativeAddon: true, languageMode: 'ConstrainedLanguage' }).backend, 'native');

  const trust = createWorktreeTrustStore();
  assert.equal(trust.canRunSetupHooks('repo:abc'), false);
  trust.trust('repo:abc');
  assert.equal(trust.canRunSetupHooks('repo:abc'), true);
});
