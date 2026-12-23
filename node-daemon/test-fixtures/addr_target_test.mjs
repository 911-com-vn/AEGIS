import { test } from 'node:test';
import assert from 'node:assert/strict';
import { redisTarget, redisAuth, postgresTarget } from '../addr_target.mjs';

// AEGIS_REDIS_ADDR means "host:port" everywhere in AEGIS — asynq's
// RedisClientOpt.Addr, the budget cycle detector, the automation occurrence
// locker, and the test constant "127.0.0.1:16379". The healthcheck used to
// read AEGIS_REDIS_URL and parse it with new URL(), so it never saw the
// variable the system actually uses and its Redis check was silently skipped.
test('redisTarget accepts host:port', () => {
  assert.deepEqual(redisTarget('127.0.0.1:6379'), { host: '127.0.0.1', port: '6379' });
  assert.deepEqual(redisTarget('localhost:6379'), { host: 'localhost', port: '6379' });
});

test('redisTarget accepts a URL, for a Redis that needs a password', () => {
  assert.deepEqual(redisTarget('redis://alice:s3cret@redis.internal:6380/2'), {
    host: 'redis.internal',
    port: '6380',
  });
});

test('redisTarget defaults the port when none is given', () => {
  assert.deepEqual(redisTarget('redis.internal'), { host: 'redis.internal', port: '6379' });
  assert.deepEqual(redisTarget('redis://redis.internal'), { host: 'redis.internal', port: '6379' });
});

test('redisTarget handles a bracketed IPv6 host', () => {
  assert.deepEqual(redisTarget('[::1]:6379'), { host: '::1', port: '6379' });
});

test('redisAuth extracts credentials from redis:// URLs and ignores host:port', () => {
  assert.equal(redisAuth('127.0.0.1:6379'), null);
  assert.equal(redisAuth('redis://127.0.0.1:6379/1'), null);
  assert.deepEqual(redisAuth('redis://:s3cret%21@127.0.0.1:6379/1'), {
    username: '',
    password: 's3cret!',
  });
  assert.deepEqual(redisAuth('redis://alice:s3cret@redis.internal:6380/2'), {
    username: 'alice',
    password: 's3cret',
  });
});

// AEGIS_PG_DSN is what the gateway reads (cmd/gatewayd/main.go). The
// healthcheck used to read AEGIS_PG_URL, a name nothing else reads.
test('postgresTarget accepts the postgres:// DSN form', () => {
  assert.deepEqual(postgresTarget('postgres://postgres@100.65.24.76:5432/aegis?sslmode=prefer'), {
    host: '100.65.24.76',
    port: '5432',
  });
});

test('postgresTarget accepts the libpq key=value form', () => {
  assert.deepEqual(postgresTarget('host=db.internal port=5544 user=postgres'), {
    host: 'db.internal',
    port: '5544',
  });
});

test('postgresTarget falls back to a local default', () => {
  assert.deepEqual(postgresTarget('postgres://'), { host: '', port: '5432' });
});
