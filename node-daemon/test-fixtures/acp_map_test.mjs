// F-learnings Task 11 production: mapACPUpdate contract, driven with shapes
// captured LIVE against claude-code-acp (2026-09-14).
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mapACPUpdate } from '../executors/acp.mjs';
import { AUTH_PROBES } from '../auth_probe.mjs';
import { ENGINES } from '../executors/engine_matrix.mjs';

test('agent_message_chunk maps to run.output.delta', () => {
  const events = mapACPUpdate({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: '1+1=2' } });
  assert.deepEqual(events, [{ kind: 'stdout', event: { type: 'run.output.delta', text: '1+1=2' } }]);
});

test('non-text chunks map to a generic run.output.chunk', () => {
  const events = mapACPUpdate({ sessionUpdate: 'agent_message_chunk', content: { type: 'image' } });
  assert.equal(events[0].event.type, 'run.output.chunk');
});

test('tool_call updates map to run.tool.invoked', () => {
  const events = mapACPUpdate({ sessionUpdate: 'tool_call', title: 'read_file' });
  assert.equal(events[0].event.type, 'run.tool.invoked');
  assert.equal(events[0].event.tool_name, 'read_file');
});

test('null/unknown updates produce no events', () => {
  assert.deepEqual(mapACPUpdate(null), []);
  assert.deepEqual(mapACPUpdate({ sessionUpdate: 'user_message_chunk' }), []);
});

test('AUTH_PROBES covers acp (no probe - adapter auth via agentMethods)', () => {
  for (const engine of Object.keys(ENGINES)) {
    assert.ok(AUTH_PROBES[engine], 'AUTH_PROBES missing ' + engine);
  }
});
