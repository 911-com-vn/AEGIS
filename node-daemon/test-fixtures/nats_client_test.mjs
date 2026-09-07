// node-daemon/test-fixtures/nats_client_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { createNatsClient, subjectFor } from '../nats_client.mjs';

test('subjectFor constructs canonical subject', () => {
  const subj = subjectFor({
    workspaceId: 'ws_test',
    domain: 'run',
    nodeId: 'node_test',
    runId: 'run_01J7Z8',
    type: 'output.delta',
  });
  assert.equal(subj, 'aegis.v1.ws_test.run.node_test.run_01J7Z8.output.delta');
});

test('createNatsClient connects and publishes', async (t) => {
  let client;
  try {
    client = await createNatsClient({ url: 'nats://localhost:4222' });
  } catch (err) {
    t.skip(`NATS not running (${err.message})`);
    return;
  }
  try {
    const subj = subjectFor({
      workspaceId: 'ws_test', domain: 'run',
      nodeId: 'node_test', runId: 'run_test', type: 'started',
    });
    await client.publish(subj, JSON.stringify({ schema_version: '1.0', event_id: 'evt_x', seq: 1, type: 'run.started' }));
  } finally {
    await client.close();
  }
});