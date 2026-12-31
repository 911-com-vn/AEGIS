import test from 'node:test';
import assert from 'node:assert/strict';
import {
  HARD_CEILING_READONLY,
  HARD_CEILING_WRITE,
  WIND_DOWN_GRACE_CALLS,
  createToolBudgetTracker,
  resolveEffectiveToolBudget,
} from '../tool_budget.mjs';

test('resolveEffectiveToolBudget honors dispatch > env > legacy default and enforces ceilings', () => {
  assert.equal(resolveEffectiveToolBudget({ profile: 'readonly' }).maxToolCalls, 40);
  assert.equal(resolveEffectiveToolBudget({ profile: 'coding' }).maxToolCalls, 0);
  assert.equal(resolveEffectiveToolBudget({ dispatchMaxToolCalls: 90, envMaxToolCalls: 50, profile: 'readonly' }).maxToolCalls, 90);
  assert.equal(resolveEffectiveToolBudget({ dispatchMaxToolCalls: 999, profile: 'readonly' }).maxToolCalls, HARD_CEILING_READONLY);
  assert.equal(resolveEffectiveToolBudget({ dispatchMaxToolCalls: 999, profile: 'coding' }).maxToolCalls, HARD_CEILING_WRITE);
});

test('createToolBudgetTracker emits soft_warn, wind_down, and hard_kill after grace', () => {
  const b = resolveEffectiveToolBudget({ dispatchMaxToolCalls: 20, profile: 'readonly' });
  assert.equal(b.softToolCalls, 17);
  assert.equal(b.hardLimit, 20 + WIND_DOWN_GRACE_CALLS);

  const tracker = createToolBudgetTracker(b);
  const actions = [];
  for (let i = 1; i <= 26; i += 1) {
    actions.push([i, tracker.record().action]);
  }
  assert.equal(actions.find(([i]) => i === 17)[1], 'soft_warn');
  assert.equal(actions.find(([i]) => i === 21)[1], 'wind_down');
  assert.equal(actions.find(([i]) => i === 25)[1], 'ok');
  assert.equal(actions.find(([i]) => i === 26)[1], 'hard_kill');
});
