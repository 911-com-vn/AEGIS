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

test('createNatsClient reuses existing AEGIS_RUN_EVENTS stream without overlap error', async (t) => {
  const { connect } = await import('@nats-io/transport-node');
  const { jetstreamManager } = await import('@nats-io/jetstream');
  const natsUrl = process.env.AEGIS_TEST_NATS_URL || 'nats://localhost:4222';
  let nc;
  try {
    nc = await connect({ servers: natsUrl, name: 'test-precreate-stream' });
  } catch (err) {
    t.skip(`NATS not running (${err.message})`);
    return;
  }
  try {
    const jsm = await jetstreamManager(nc);
    let hadExisting = false;
    try {
      await jsm.streams.find('aegis.v1.*.run.>');
      hadExisting = true;
    } catch { /* none yet */ }
    if (!hadExisting) {
      await jsm.streams.add({
        name: 'AEGIS_RUN_EVENTS',
        subjects: ['aegis.v1.*.run.>'],
        storage: 'file',
      });
    }
    const client = await createNatsClient({ url: natsUrl });
    await client.close();
  } finally {
    await nc.close();
  }
});