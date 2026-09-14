// tests/integration/deepseek_discovery_test.mjs
//
// Model discovery from the provider (AO item 5) instead of a hard-coded model
// id. The regression this guards: "deepseek-v4.1-flash" is a marketing name,
// the API model id is "deepseek-flash", and a hard-coded table of marketing
// names returns HTTP 400 mid-run. Discovery validates against the live catalog
// before the run, so the bad name surfaces as an early warning, not a failure
// in the middle of a session.
//
// Run: node --test tests/integration/deepseek_discovery_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';
import {
  modelFingerprint,
  makeModelCache,
  pickDefaultModel,
  resolveModel,
} from '../../node-daemon/executors/deepseek_discovery.mjs';

function fakeFetch(models) {
  return async () => ({
    ok: true,
    json: async () => ({ object: 'list', data: models.map((id) => ({ id: id, object: 'model' })) }),
  });
}

const CATALOG = ['deepseek-flash', 'deepseek-v4-pro'];

test('discovers a catalog and picks the preferred default', async () => {
  const r = await resolveModel({ base: 'https://api.deepseek.com', apiKey: 'k', fetchImpl: fakeFetch(CATALOG) });
  assert.equal(r.model, 'deepseek-flash');
  assert.equal(r.source, 'discovered');
  assert.deepEqual(r.catalog, CATALOG);
  assert.equal(r.warning, null);
});

test('an explicit env model wins and is validated', async () => {
  const r = await resolveModel({ base: 'b', apiKey: 'k', envModel: 'deepseek-v4-pro', fetchImpl: fakeFetch(CATALOG) });
  assert.equal(r.model, 'deepseek-v4-pro');
  assert.equal(r.source, 'env');
  assert.equal(r.warning, null);
});

test('THE REGRESSION: a marketing model name not in the catalog warns early', async () => {
  const r = await resolveModel({ base: 'b', apiKey: 'k', envModel: 'deepseek-v4.1-flash', fetchImpl: fakeFetch(CATALOG) });
  assert.equal(r.model, 'deepseek-v4.1-flash');
  assert.ok(r.warning && r.warning.includes('HTTP 400'), 'the bad name must warn before the run');
});

test('catalogs are cached by fingerprint: one discovery, many runs', async () => {
  const cache = makeModelCache({ now: () => 0, ttlMs: 1e9 });
  let calls = 0;
  const fetchImpl = async () => {
    calls += 1;
    return { ok: true, json: async () => ({ data: CATALOG.map((id) => ({ id: id })) }) };
  };
  await resolveModel({ base: 'b', apiKey: 'k', cache: cache, fetchImpl: fetchImpl });
  await resolveModel({ base: 'b', apiKey: 'k', cache: cache, fetchImpl: fetchImpl });
  await resolveModel({ base: 'b', apiKey: 'k', cache: cache, fetchImpl: fetchImpl });
  assert.equal(calls, 1, 'the catalog must be discovered once, not once per run');
});

test('fails open on discovery error: fallback + warning, run not blocked', async () => {
  const r = await resolveModel({ base: 'b', apiKey: 'k', fetchImpl: async () => { throw new Error('network'); } });
  assert.equal(r.model, 'deepseek-flash');
  assert.equal(r.source, 'fallback');
  assert.ok(r.warning && r.warning.includes('fallback'));
});

test('the fingerprint separates endpoints and keys', () => {
  const a1 = modelFingerprint({ base: 'a', apiKey: 'k' });
  assert.notEqual(a1, modelFingerprint({ base: 'b', apiKey: 'k' }));
  assert.notEqual(a1, modelFingerprint({ base: 'a', apiKey: 'k2' }));
  assert.equal(a1, modelFingerprint({ base: 'a', apiKey: 'k' }));
});

test('pickDefaultModel falls back to the documented default', () => {
  assert.equal(pickDefaultModel(null), 'deepseek-flash');
  assert.equal(pickDefaultModel(['deepseek-v4-pro']), 'deepseek-v4-pro');
  assert.equal(pickDefaultModel(['other', 'deepseek-flash']), 'deepseek-flash');
});
