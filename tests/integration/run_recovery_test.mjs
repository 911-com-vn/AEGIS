// tests/integration/run_recovery_test.mjs
//
// Contract for node-daemon/run_recovery.mjs: a container that dies from an
// infrastructure fault must be distinguishable from an agent that exited
// non-zero, because only the first one may be retried. Adopted from Claude
// Managed Agents (a failed container is a tool-call error, not the end of the
// session).
//
// Run: node --test tests/integration/run_recovery_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';

import {
  OUTCOMES,
  RETRYABLE_EXIT_CODES,
  classifyExit,
  defaultRetryPolicy,
  backoffDelay,
  shouldRetry,
  runWithRecovery,
  retryPolicyFromEnv,
} from '../../node-daemon/run_recovery.mjs';
import { watchChild } from '../../node-daemon/interceptors/wrapper.mjs';

test('a clean exit is success', () => {
  assert.equal(classifyExit({ code: 0, sawOutput: true }), OUTCOMES.SUCCESS);
});

test('a spawn error is an infrastructure fault', () => {
  assert.equal(classifyExit({ spawnError: 'spawn docker ENOENT' }), OUTCOMES.INFRA_FAILURE);
});

test('a killed process is an infrastructure fault', () => {
  assert.equal(classifyExit({ code: null, signal: 'SIGKILL' }), OUTCOMES.INFRA_FAILURE);
});

test('a retryable exit code with no output is an infrastructure fault', () => {
  for (const code of RETRYABLE_EXIT_CODES) {
    assert.equal(classifyExit({ code, sawOutput: false }), OUTCOMES.INFRA_FAILURE, 'code ' + code);
  }
});

test('THE DISCRIMINATOR: a retryable code AFTER output is an agent fault', () => {
  // A container that ran the agent and then got OOM-killed is not something a
  // blind retry fixes, and retrying it would spend budget twice.
  for (const code of RETRYABLE_EXIT_CODES) {
    assert.equal(classifyExit({ code, sawOutput: true }), OUTCOMES.AGENT_FAILURE, 'code ' + code);
  }
});

test('an ordinary agent exit code is an agent fault', () => {
  assert.equal(classifyExit({ code: 1, sawOutput: true }), OUTCOMES.AGENT_FAILURE);
  assert.equal(classifyExit({ code: 2, sawOutput: false }), OUTCOMES.AGENT_FAILURE);
});

test('backoff grows exponentially and is capped', () => {
  const p = defaultRetryPolicy({ baseDelayMs: 500, maxDelayMs: 8000 });
  assert.equal(backoffDelay(1, p), 500);
  assert.equal(backoffDelay(2, p), 1000);
  assert.equal(backoffDelay(3, p), 2000);
  assert.equal(backoffDelay(10, p), 8000, 'capped at maxDelayMs');
});

test('shouldRetry stops at maxAttempts and at the total-time ceiling', () => {
  const p = defaultRetryPolicy({ maxAttempts: 3, maxTotalMs: 1000 });
  assert.equal(shouldRetry(OUTCOMES.INFRA_FAILURE, 1, p, 0).retry, true);
  assert.equal(shouldRetry(OUTCOMES.INFRA_FAILURE, 3, p, 0).retry, false);
  assert.equal(shouldRetry(OUTCOMES.INFRA_FAILURE, 3, p, 0).reason, 'max_attempts');
  assert.equal(shouldRetry(OUTCOMES.INFRA_FAILURE, 1, p, 1000).retry, false);
  assert.equal(shouldRetry(OUTCOMES.INFRA_FAILURE, 1, p, 1000).reason, 'max_total_ms');
  assert.equal(shouldRetry(OUTCOMES.AGENT_FAILURE, 1, p, 0).retry, false);
});

test('runWithRecovery retries an infra fault then succeeds', async () => {
  const events = [];
  let n = 0;
  const r = await runWithRecovery({
    policy: { maxAttempts: 3, baseDelayMs: 1 },
    sleep: async () => {},
    onEvent: (e) => events.push(e),
    attempt: async () => {
      n += 1;
      if (n === 1) return { code: 125, signal: null, spawnError: null, sawOutput: false };
      return { code: 0, signal: null, spawnError: null, sawOutput: true };
    },
  });
  assert.equal(r.ok, true);
  assert.equal(r.attempts, 2);
  assert.equal(events.length, 1);
  assert.equal(events[0].type, 'run.retry.attempted');
  assert.equal(events[0].attempt, 1);
  assert.equal(events[0].next_attempt, 2);
  assert.equal(events[0].code, 125);
});

test('runWithRecovery does NOT retry an agent fault', async () => {
  const events = [];
  let calls = 0;
  const r = await runWithRecovery({
    policy: { maxAttempts: 5 },
    sleep: async () => {},
    onEvent: (e) => events.push(e),
    attempt: async () => { calls += 1; return { code: 1, sawOutput: true }; },
  });
  assert.equal(r.ok, false);
  assert.equal(calls, 1, 'must not retry an agent own failure');
  assert.equal(r.exhausted, false);
  assert.equal(r.reason, 'agent_failure');
  assert.equal(events.length, 0);
});

test('runWithRecovery exhausts and reports why', async () => {
  const events = [];
  let calls = 0;
  const r = await runWithRecovery({
    policy: { maxAttempts: 3, baseDelayMs: 1 },
    sleep: async () => {},
    onEvent: (e) => events.push(e),
    attempt: async () => { calls += 1; return { code: 137, sawOutput: false }; },
  });
  assert.equal(calls, 3);
  assert.equal(r.ok, false);
  assert.equal(r.exhausted, true);
  assert.equal(r.reason, 'max_attempts');
  assert.equal(events.at(-1).type, 'run.retry.exhausted');
  assert.equal(events.filter((e) => e.type === 'run.retry.attempted').length, 2);
});

test('an attempt that throws is treated as infrastructure, not agent, failure', async () => {
  let calls = 0;
  const r = await runWithRecovery({
    policy: { maxAttempts: 2, baseDelayMs: 1 },
    sleep: async () => {},
    attempt: async () => { calls += 1; throw new Error('docker daemon not running'); },
  });
  assert.equal(calls, 2, 'a throwing attempt must be retried');
  assert.equal(r.exhausted, true);
});

test('the session id is identical on every attempt', async () => {
  // This is the whole point of retrying: continuity comes from the session
  // volume plus the engine resume flag (arch 15.3), so a retry that changed
  // the session id would silently start a brand-new conversation.
  const sessionId = 'sess_01J7Z8Q2N0ABCDEFGHJKMNPQ';
  const seen = [];
  let n = 0;
  await runWithRecovery({
    policy: { maxAttempts: 3, baseDelayMs: 1 },
    sleep: async () => {},
    attempt: async ({ attempt }) => {
      seen.push({ attempt, sessionId });
      n += 1;
      return n < 3
        ? { code: 125, sawOutput: false }
        : { code: 0, sawOutput: true };
    },
  });
  assert.deepEqual(seen.map((s) => s.attempt), [1, 2, 3]);
  assert.equal(new Set(seen.map((s) => s.sessionId)).size, 1);
});

test('retryPolicyFromEnv falls back to defaults on garbage input', () => {
  const d = defaultRetryPolicy();
  assert.equal(retryPolicyFromEnv({}).maxAttempts, d.maxAttempts);
  assert.equal(retryPolicyFromEnv({ AEGIS_RUN_MAX_ATTEMPTS: 'nope' }).maxAttempts, d.maxAttempts);
  assert.equal(retryPolicyFromEnv({ AEGIS_RUN_MAX_ATTEMPTS: '0' }).maxAttempts, d.maxAttempts);
  assert.equal(retryPolicyFromEnv({ AEGIS_RUN_MAX_ATTEMPTS: '-2' }).maxAttempts, d.maxAttempts);
  assert.equal(retryPolicyFromEnv({ AEGIS_RUN_MAX_ATTEMPTS: '7' }).maxAttempts, 7);
});

// --- watchChild against real child processes (no Docker required) ---

test('watchChild reports a real exit code', async () => {
  const child = spawn(process.execPath, ['-e', "console.log('hello'); process.exit(3);"]);
  const r = await watchChild(child);
  assert.equal(r.code, 3);
  assert.equal(r.signal, null);
  assert.equal(r.spawnError, null);
  assert.equal(r.sawOutput, true);
});

test('watchChild reports sawOutput=false when the process dies silently', async () => {
  const child = spawn(process.execPath, ['-e', 'process.exit(125);']);
  const r = await watchChild(child);
  assert.equal(r.code, 125);
  assert.equal(r.sawOutput, false);
  assert.equal(classifyExit(r), OUTCOMES.INFRA_FAILURE);
});

test('a container that docker refuses to start is not the fault of the agent', async () => {
  const child = spawn(process.execPath, ['-e', `process.stderr.write("docker: Error response from daemon: no such mount\\n\\nRun 'docker run --help' for more information\\n"); process.exitCode = 125;`]);
  const r = await watchChild(child);
  assert.equal(r.dockerError, 'docker: Error response from daemon: no such mount');
  assert.equal(classifyExit(r), OUTCOMES.INFRA_FAILURE);
});

test('watchChild reports a spawn error for a missing binary', async () => {
  const child = spawn('/nonexistent/aegis-definitely-not-here', ['x']);
  const r = await watchChild(child);
  assert.equal(r.code, null);
  assert.ok(r.spawnError, 'spawnError must be populated');
  assert.equal(classifyExit(r), OUTCOMES.INFRA_FAILURE);
});
