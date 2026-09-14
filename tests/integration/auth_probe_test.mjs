// tests/integration/auth_probe_test.mjs - R6-style sync: AUTH_PROBES covers
// every engine, and doc section 5 mirrors the module.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';
import { AUTH_PROBES } from '../../node-daemon/auth_probe.mjs';
import { ENGINES } from '../../node-daemon/executors/engine_matrix.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const doc = readFileSync(join(here, '..', '..', 'docs', 'architecture', 'engine-provider-matrix.md'), 'utf8');

test('every engine has an auth-probe entry', () => {
  for (const engine of Object.keys(ENGINES)) {
    assert.ok(AUTH_PROBES[engine], 'AUTH_PROBES missing engine ' + engine);
  }
});

test('doc section 5 lists the probe commands the module ships', () => {
  assert.match(doc, /## 5\. Auth probe/);
  for (const [engine, spec] of Object.entries(AUTH_PROBES)) {
    if (spec.none) continue;
    assert.ok(doc.includes(spec.cmd), 'doc missing probe cmd ' + spec.cmd + ' for ' + engine);
  }
  assert.match(doc, /unknown/, 'doc must state unknown-does-not-guess');
});
