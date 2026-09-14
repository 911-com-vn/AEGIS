// tests/integration/mock_dispatch_e2e_test.mjs (F-learnings Task 10)
//
// Keyless dispatch-pipeline test: the mock engine walks the SAME
// onAgentEvent contract the real engines walk, and the envelope assembly
// mirrors daemon.mjs emitEnv (seq strictly increasing per run, R2).
// Scope note: the HTTP-to-Asynq hop is Go-tested (tests/unit/gateway); this
// test covers the node-side pipeline end to end WITHOUT any API key or
// network - the reason a mock engine exists at all (OpenHands
// playwright.mock-llm pattern).

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { runMockEngine } from '../../node-daemon/executors/mock_engine.mjs';
import { runsInContainer } from '../../node-daemon/executors/engine_matrix.mjs';

// Mirror of daemon.mjs onAgentEvent + emitEnv (the contract under test).
function makePipeline() {
  const published = [];
  let seq = 0;
  const emitEnv = (type, extra = {}) => {
    seq += 1;
    published.push({
      schema_version: '1.0',
      event_id: 'evt_' + seq,
      seq,
      occurred_at: new Date().toISOString(),
      run_id: 'run_mock',
      type,
      ...extra,
    });
  };
  const onAgentEvent = (e) => {
    const kind = e.kind === 'raw_stdout' ? 'stdout' : e.kind;
    if (kind === 'stdout' || kind === 'turn_event') {
      emitEnv('stdout', e.event ?? (e.line ? { line: e.line } : {}));
    } else if (kind === 'eof') {
      emitEnv('completed', { status: 'COMPLETED', exit_code: e.code ?? 0 });
    } else if (kind === 'failed' || kind === 'error') {
      emitEnv('failed', { status: 'FAILED', error: e.error || '' });
    }
  };
  return { published, onAgentEvent };
}

test('default mock script walks the full pipeline with monotonic seq', () => {
  const pipe = makePipeline();
  const n = runMockEngine('kiem tra khong key', pipe.onAgentEvent, { env: {} });
  assert.equal(pipe.published.length, n + 1, 'every scripted event plus exactly one terminal event');
  const seqs = pipe.published.map((e) => e.seq);
  for (let i = 1; i < seqs.length; i++) {
    assert.ok(seqs[i] > seqs[i - 1], 'seq must be strictly increasing (R2)');
  }
  const last = pipe.published[pipe.published.length - 1];
  assert.equal(last.type, 'completed');
  assert.equal(last.status, 'COMPLETED');
  assert.equal(last.exit_code, 0);
  // Documented daemon quirk: emitEnv spreads the event AFTER the envelope
  // type, so a scripted event carrying its own type field overrides the
  // envelope type on stdout events (the NATS subject still says stdout).
  assert.equal(pipe.published[0].type, 'run.output.delta');
  assert.equal(pipe.published[1].type, 'run.tool.invoked');
  assert.equal(pipe.published[2].type, 'run.approval.requested');
});

test('AEGIS_MOCK_SCRIPT drives custom events verbatim; malformed script falls back', () => {
  const pipe = makePipeline();
  const script = JSON.stringify([{ type: 'run.note', text: 'custom' }, { type: 'run.approval.requested', risk: 'read' }]);
  runMockEngine('x', pipe.onAgentEvent, { env: { AEGIS_MOCK_SCRIPT: script } });
  assert.equal(pipe.published.filter((e) => e.type === 'run.note').length, 1);
  assert.equal(pipe.published.filter((e) => e.type === 'run.approval.requested').length, 1);
  const bad = makePipeline();
  runMockEngine('x', bad.onAgentEvent, { env: { AEGIS_MOCK_SCRIPT: 'not-json' } });
  assert.equal(bad.published.filter((e) => e.type === 'run.output.delta').length, 1, 'malformed script falls back to default');
});

test('mock engine never leaves the node and needs no provider credentials', () => {
  assert.equal(runsInContainer('mock'), false, 'mock must not run in the worker container');
  const pipe = makePipeline();
  const env = { AEGIS_MOCK_SCRIPT: JSON.stringify([{ type: 'run.output.delta', text: 'x' }]) };
  for (const k of Object.keys(process.env)) {
    if (/API_KEY|AUTH_TOKEN|SECRET/.test(k)) delete env[k];
  }
  runMockEngine('x', pipe.onAgentEvent, { env });
  assert.ok(pipe.published.length >= 2);
});
