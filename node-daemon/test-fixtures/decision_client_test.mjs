import test from 'node:test';
import assert from 'node:assert/strict';
import { buildDecisionSubject, clampDecisionTimeoutMs, createNodeDecisionClient, isNodeDecisionEnabled } from '../decision_client.mjs';

test('buildDecisionSubject formats canonical workspace/run subject', () => {
  assert.equal(buildDecisionSubject('ws_1', 'run_abc'), 'aegis.v1.ws_1.decision.run_abc.eval');
  assert.equal(buildDecisionSubject('', 'run_abc'), '');
});

test('isNodeDecisionEnabled respects explicit off flags', () => {
  assert.equal(isNodeDecisionEnabled({}), true);
  assert.equal(isNodeDecisionEnabled({ AEGIS_NODE_DECISION_ENABLED: '0' }), false);
  assert.equal(isNodeDecisionEnabled({ AEGIS_NODE_DECISION_ENABLED: 'false' }), false);
});

test('createNodeDecisionClient decodes ok response and fails open on fallback/error', async () => {
  const enc = new TextEncoder();
  let lastSubject = '';
  const nats = {
    nc: {
      async request(subject, data) {
        lastSubject = subject;
        const body = JSON.parse(new TextDecoder().decode(data));
        if (body.op === 'classify_tier') {
          return { data: enc.encode(JSON.stringify({ ok: true, op: 'classify_tier', result: { tier: 'easy', confidence: 0.94, confident_downgrade: true } })) };
        }
        if (body.op === 'triage_failure') {
          return { data: enc.encode(JSON.stringify({ ok: false, fallback: true, reason: 'sovereign' })) };
        }
        throw new Error('timeout');
      },
    },
  };

  const cli = createNodeDecisionClient({ nats, workspaceId: 'ws_1', runId: 'run_9', enabled: true });
  assert.equal(cli.enabled, true);

  const tier = await cli.classifyTier({ prompt: 'fix typo' });
  assert.equal(lastSubject, 'aegis.v1.ws_1.decision.run_9.eval');
  assert.equal(tier.tier, 'easy');
  assert.equal(tier.confident_downgrade, true);

  // Sovereign/fallback returns null cleanly.
  assert.equal(await cli.triageFailure({ error_tail: 'boom' }), null);
  // Timeout/network error fails open returning null.
  assert.equal(await cli.verifyProof({ task_summary: 'x' }), null);
});

test('clampDecisionTimeoutMs bounds the Decision 2 RPC timeout', () => {
  assert.equal(clampDecisionTimeoutMs(undefined), 2000);
  assert.equal(clampDecisionTimeoutMs(0), 2000);
  assert.equal(clampDecisionTimeoutMs(-5), 2000);
  assert.equal(clampDecisionTimeoutMs(NaN), 2000);
  assert.equal(clampDecisionTimeoutMs(50), 100);
  assert.equal(clampDecisionTimeoutMs(500), 500);
  assert.equal(clampDecisionTimeoutMs(60000), 15000);
});

test('createNodeDecisionClient passes the clamped timeout to nats.nc.request', async () => {
  const enc = new TextEncoder();
  const seen = [];
  const nats = { nc: { async request(subject, data, opts) {
    seen.push(opts?.timeout);
    return { data: enc.encode(JSON.stringify({ ok: true, result: { tier: 'easy' } })) };
  } } };
  const cli = (timeoutMs) => createNodeDecisionClient({ nats, workspaceId: 'ws_1', runId: 'run_9', enabled: true, timeoutMs });
  await cli(5).classifyTier({ prompt: 'x' });
  await cli(600000).classifyTier({ prompt: 'x' });
  assert.deepEqual(seen, [100, 15000]);
});
