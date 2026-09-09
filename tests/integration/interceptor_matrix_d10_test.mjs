import { test } from 'node:test';
import assert from 'node:assert/strict';
import { selectInterceptor } from '../../node-daemon/interceptors/select.mjs';

// F12 D10: the interceptor capability matrix (docs/architecture/
// interceptor-matrix.md) is a test-enforced artifact. This test asserts
// that selectInterceptor(engine) agrees with the matrix. Adding an
// engine or capability without updating both the matrix and this test
// fails CI.

// engine -> { strategy, can_inject, can_block }
const MATRIX = {
  claude: { strategy: 'hook', can_inject: true, can_block: false },
  codex: { strategy: 'proxy', can_inject: true, can_block: true },
  qodercli: { strategy: 'proxy', can_inject: true, can_block: true },
  agy: { strategy: 'proxy', can_inject: true, can_block: true },
  opencode: { strategy: 'proxy', can_inject: true, can_block: true },
  'anthropic-apikey': { strategy: 'proxy', can_inject: true, can_block: true },
  default: { strategy: 'wrapper', can_inject: false, can_block: false },
};

test('interceptor matrix: every engine matches the documented capability', () => {
  for (const [engine, expected] of Object.entries(MATRIX)) {
    const got = selectInterceptor(engine);
    assert.equal(got.strategy, expected.strategy, `engine ${engine} strategy`);
    assert.equal(got.can_inject, expected.can_inject, `engine ${engine} can_inject`);
    assert.equal(got.can_block, expected.can_block, `engine ${engine} can_block`);
  }
});

test('interceptor matrix: unknown engine falls back to wrapper', () => {
  const got = selectInterceptor('some-future-engine');
  assert.equal(got.strategy, 'wrapper');
  assert.equal(got.can_inject, false);
  assert.equal(got.can_block, false);
});
