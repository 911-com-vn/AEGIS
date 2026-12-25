import { test } from 'node:test';
import assert from 'node:assert/strict';
import { natsConnectOptions, redactNatsUrl } from '../nats_url.mjs';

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
