import test from 'node:test';
import assert from 'node:assert/strict';
import { createSubagentTracker } from '../executors/subagent_tracker.mjs';

test('subagent tracker stays busy until background work finishes and rolls up tokens', () => {
  const t = createSubagentTracker('run_parent');
  assert.equal(t.isIdle(), true);
  t.setMainBusy(true);
  t.startBackground('sub_1');
  t.startBackground('sh_1');
  t.setMainBusy(false);
  assert.equal(t.isIdle(), false);
  assert.equal(t.activeCount(), 2);

  t.recordUsage('main', { inputTokens: 100, outputTokens: 50, costUsd: 0.01 });
  t.recordUsage('sub_1', { inputTokens: 200, outputTokens: 80, costUsd: 0.02 });
  t.finishBackground('sub_1');
  assert.equal(t.isIdle(), false);
  t.finishBackground('sh_1');
  assert.equal(t.isIdle(), true);

  const r = t.rollup();
  assert.equal(r.inputTokens, 300);
  assert.equal(r.outputTokens, 130);
  assert.equal(r.costUsd, 0.03);
});
