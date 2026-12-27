import { test } from 'node:test';
import assert from 'node:assert/strict';
import { classifyHostEof } from '../eof_classify.mjs';

test('classifyHostEof maps exit 0 to completed', () => {
  const r = classifyHostEof({ code: 0, cancelled: false });
  assert.equal(r.type, 'completed');
  assert.equal(r.status, 'COMPLETED');
  assert.equal(r.exitCode, 0);
  assert.equal(r.recordSuccess, true);
  assert.equal(r.recordFailure, false);
});

test('classifyHostEof maps non-zero exit to failed', () => {
  const r = classifyHostEof({ code: 1, cancelled: false });
  assert.equal(r.type, 'failed');
  assert.equal(r.status, 'FAILED');
  assert.equal(r.exitCode, 1);
  assert.equal(r.recordSuccess, false);
  assert.equal(r.recordFailure, true);
  assert.match(r.error, /code 1/);
});

test('classifyHostEof maps exit 130 and cancelled flag to cancelled', () => {
  const r130 = classifyHostEof({ code: 130, cancelled: false });
  assert.equal(r130.type, 'cancelled');
  assert.equal(r130.status, 'CANCELLED');
  assert.equal(r130.recordFailure, false);

  const rCancel = classifyHostEof({ code: 0, cancelled: true });
  assert.equal(rCancel.type, 'cancelled');
  assert.equal(rCancel.status, 'CANCELLED');
});
