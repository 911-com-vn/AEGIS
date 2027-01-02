import test from 'node:test';
import assert from 'node:assert/strict';
import { evaluateProbeTransitions } from './aegis-watchdog.mjs';

test('evaluateProbeTransitions alerts after failThreshold consecutive failures and sends RECOVERED once', () => {
  let state = {};

  // Failure #1: below threshold (2) -> no alert yet
  let step = evaluateProbeTransitions(state, [{ name: 'gatewayd', target: 'https://gw/healthz', ok: false, detail: 'timeout' }], { failThreshold: 2 });
  assert.equal(step.events.length, 0);
  state = step.nextState;

  // Failure #2: hits threshold -> OUTAGE emitted once
  step = evaluateProbeTransitions(state, [{ name: 'gatewayd', target: 'https://gw/healthz', ok: false, detail: 'timeout' }], { failThreshold: 2 });
  assert.equal(step.events.length, 1);
  assert.equal(step.events[0].kind, 'OUTAGE');
  state = step.nextState;

  // Failure #3: already alerted -> no duplicate spam
  step = evaluateProbeTransitions(state, [{ name: 'gatewayd', target: 'https://gw/healthz', ok: false, detail: 'timeout' }], { failThreshold: 2 });
  assert.equal(step.events.length, 0);
  state = step.nextState;

  // Healthy again -> RECOVERED emitted once
  step = evaluateProbeTransitions(state, [{ name: 'gatewayd', target: 'https://gw/healthz', ok: true, detail: 'HTTP 200' }], { failThreshold: 2 });
  assert.equal(step.events.length, 1);
  assert.equal(step.events[0].kind, 'RECOVERED');
  state = step.nextState;

  // Still healthy -> no events
  step = evaluateProbeTransitions(state, [{ name: 'gatewayd', target: 'https://gw/healthz', ok: true, detail: 'HTTP 200' }], { failThreshold: 2 });
  assert.equal(step.events.length, 0);
});
