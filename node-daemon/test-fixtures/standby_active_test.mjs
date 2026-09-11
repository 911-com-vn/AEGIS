import { test } from 'node:test';
import assert from 'node:assert/strict';
import { parseStandbyPayload, shouldSpawn, standbySubject } from '../standby_gate.mjs';

test('subject', () => {
  assert.equal(standbySubject('node_a'), 'aegis.v1.cluster.node.node_a.standby');
});

test('parse', () => {
  assert.deepEqual(parseStandbyPayload(Buffer.from('{"active":false}')), { active: false });
  assert.equal(parseStandbyPayload(Buffer.from('nope')), null);
});

test('shouldSpawn', () => {
  assert.equal(shouldSpawn(true), true);
  assert.equal(shouldSpawn(false), false);
});
