import test from 'node:test';
import assert from 'node:assert/strict';
import { buildDecisionSubject, createNodeDecisionClient, isNodeDecisionEnabled } from '../decision_client.mjs';

test('buildDecisionSubject formats canonical workspace/run subject', () => {
  assert.equal(buildDecisionSubject('ws_1', 'run_abc'), 'aegis.v1.ws_1.run.run_abc.decision.eval');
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
  assert.equal(lastSubject, 'aegis.v1.ws_1.run.run_9.decision.eval');
  assert.equal(tier.tier, 'easy');
  assert.equal(tier.confident_downgrade, true);

  // Sovereign/fallback returns null cleanly.
  assert.equal(await cli.triageFailure({ error_tail: 'boom' }), null);
  // Timeout/network error fails open returning null.
  assert.equal(await cli.verifyProof({ task_summary: 'x' }), null);
});
