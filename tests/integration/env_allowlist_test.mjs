// tests/integration/env_allowlist_test.mjs
//
// Contract for node-daemon/env_allowlist.mjs: only the env vars an engine
// DECLARES in engine_matrix.mjs may reach the agent. The regression this
// guards is the old prefix match /^(ANTHROPIC_|OPENAI_)/, which forwarded
// anything sharing a prefix.
//
// Run: node --test tests/integration/env_allowlist_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';

import {
  pickEngineEnv,
  extraEnvNames,
  withheldCredentialNames,
  EXTRA_ENV_VAR,
} from '../../node-daemon/env_allowlist.mjs';
import { authEnvFor } from '../../node-daemon/executors/engine_matrix.mjs';

const ENV = {
  ANTHROPIC_API_KEY: 'sk-ant-real-key-1234567890',
  ANTHROPIC_AUTH_TOKEN: 'tok-real-1234567890',
  ANTHROPIC_BASE_URL: 'https://api.example/anthropic',
  ANTHROPIC_MODEL: 'some-model',
  // Same prefix, NOT declared: the regression case.
  ANTHROPIC_ADMIN_KEY: 'sk-ant-admin-MUST-NOT-LEAK',
  OPENAI_API_KEY: 'sk-openai-1234567890',
  OPENAI_BASE_URL: 'https://api.openai.com/v1',
  OPENAI_ORG_ID: 'org-MUST-NOT-LEAK',
  DEEPSEEK_API_KEY: 'sk-deepseek-1234567890',
  UNRELATED: 'x',
};

test('claude receives exactly its declared authEnv', () => {
  const got = Object.keys(pickEngineEnv('claude', ENV)).sort();
  assert.deepEqual(got, authEnvFor('claude').slice().sort());
});

test('THE REGRESSION: an undeclared var sharing a prefix is NOT forwarded', () => {
  const claude = pickEngineEnv('claude', ENV);
  assert.equal(claude.ANTHROPIC_ADMIN_KEY, undefined);
  assert.equal(claude.OPENAI_ORG_ID, undefined);
  assert.equal(claude.DEEPSEEK_API_KEY, undefined);
  assert.equal(claude.UNRELATED, undefined);
});

test('codex does not receive anthropic credentials', () => {
  const codex = pickEngineEnv('codex', ENV);
  assert.equal(codex.OPENAI_API_KEY, ENV.OPENAI_API_KEY);
  assert.equal(codex.ANTHROPIC_API_KEY, undefined);
  assert.equal(codex.ANTHROPIC_AUTH_TOKEN, undefined);
});

test('a host engine with no declared authEnv receives nothing', () => {
  assert.equal(authEnvFor('agy').length, 0);
  assert.deepEqual(pickEngineEnv('agy', ENV), {});
});

test('an unknown engine falls back to the default engine set, not to everything', () => {
  const got = pickEngineEnv('totally-made-up', ENV);
  assert.deepEqual(Object.keys(got).sort(), authEnvFor('claude').slice().sort());
});

test('empty and missing values are skipped', () => {
  const got = pickEngineEnv('codex', { OPENAI_API_KEY: '', OPENAI_BASE_URL: undefined });
  assert.deepEqual(got, {});
});

test('$EXTRA_ENV_VAR adds an explicitly named variable', () => {
  const env = { ...ENV, [EXTRA_ENV_VAR]: 'ANTHROPIC_ADMIN_KEY, OPENAI_ORG_ID' };
  const got = pickEngineEnv('claude', env);
  assert.equal(got.ANTHROPIC_ADMIN_KEY, ENV.ANTHROPIC_ADMIN_KEY);
  assert.equal(got.OPENAI_ORG_ID, ENV.OPENAI_ORG_ID);
});

test('extraEnvNames ignores junk instead of passing it through', () => {
  // A name that is not an identifier must never become an -e flag.
  assert.deepEqual(extraEnvNames({ [EXTRA_ENV_VAR]: 'GOOD_ONE, bad name, 1LEADING, ;rm -rf /, ok_2' }), [
    'GOOD_ONE',
    'ok_2',
  ]);
  assert.deepEqual(extraEnvNames({ [EXTRA_ENV_VAR]: '' }), []);
  assert.deepEqual(extraEnvNames({}), []);
});

test('withheldCredentialNames reports what exists here but did not cross', () => {
  const names = withheldCredentialNames('claude', ENV);
  assert.ok(names.includes('ANTHROPIC_ADMIN_KEY'));
  assert.ok(names.includes('DEEPSEEK_API_KEY'));
  assert.ok(!names.includes('ANTHROPIC_API_KEY'), 'declared vars are not withheld');
  assert.ok(!names.includes('UNRELATED'), 'only credential-looking names are reported');
});
