import { test } from 'node:test';
import assert from 'node:assert/strict';
import { natsConnectOptions, redactNatsUrl } from '../nats_url.mjs';
import { asBuffer } from '../nats_client.mjs';

test('a URL without credentials is passed through unchanged', () => {
  assert.deepEqual(natsConnectOptions('nats://localhost:4222'), { servers: 'nats://localhost:4222' });
});

test('credentials are split off and tls:// requires TLS', () => {
  assert.deepEqual(natsConnectOptions('tls://node:p%40ss@nats.internal:4222'), {
    servers: 'tls://nats.internal:4222', user: 'node', pass: 'p@ss', tls: {},
  });
});

test('logs never carry the password', () => {
  assert.equal(redactNatsUrl('tls://node:secret@nats:4222'), 'tls://***@nats:4222');
  assert.equal(redactNatsUrl('nats://nats:4222'), 'nats://nats:4222');
});

test('a message payload decodes as text, also when it is a plain Uint8Array', () => {
  const bytes = new TextEncoder().encode('xx{"run_id":"r1"}').subarray(2);
  assert.deepEqual(JSON.parse(asBuffer(bytes).toString()), { run_id: 'r1' });
});
