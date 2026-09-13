// tests/integration/load_bearing_rules_test.mjs
//
// Gates docs/architecture/load-bearing-rules.md - the single authoritative list
// of AEGIS invariants whose violation is an architectural break, not a choice.
//
// What this catches. Three times in one session the project hit the same bug
// class: the design doc asserted code had something it did not (an Inspector),
// the interceptor matrix claimed hook while the daemon ran wrapper, and the
// preflight binary check lived only in CI. All of those were invariants buried
// in prose nobody could audit. This file makes the doc itself a gate:
//
//   - every rule in the invariants table must carry an Enforced by entry;
//   - every Enforced by path must name a file that actually exists.
//
// A rule with no enforcement, or an enforcement that vanished, fails the build.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { dirname } from 'node:path';

const here = dirname(fileURLToPath(import.meta.url));
const REPO = join(here, '..', '..');
const DOC = join(REPO, 'docs', 'architecture', 'load-bearing-rules.md');

test('the load-bearing-rules doc exists', () => {
  const text = readFileSync(DOC, 'utf8');
  assert.ok(text.length > 0, DOC + ' is empty or missing');
  assert.match(text, /Load-Bearing Invariants/);
});

test('every declared rule is real and every enforcement artifact exists', () => {
  const text = readFileSync(DOC, 'utf8');
  const rows = text.split('\n').filter((l) => l.trim().startsWith('|'));
  const dataRows = rows.filter((l) => {
    const p = l.split('|').map((s) => s.trim());
    return p.length >= 5 && /^R[0-9]+$/.test(p[1]); // only ID-bearing rows
  });
  assert.ok(dataRows.length >= 10, 'expected at least 10 invariants, got ' + dataRows.length);

  const ids = new Set();
  for (const row of dataRows) {
    const p = row.split('|').map((s) => s.trim());
    const id = p[1];
    const rule = p[2];
    const enforced = p[4];
    ids.add(id);
    assert.ok(rule && rule.length > 0, id + ' has an empty Rule');
    assert.ok(
      enforced && enforced.length > 0,
      id + ' has no Enforced by - a load-bearing rule must name its gate',
    );
    for (const artifact of enforced.split(',')) {
      const path = artifact.trim();
      if (!path) continue;
      // readFileSync throws if the artifact is gone; that is the gate.
      assert.ok(readFileSync(join(REPO, path), 'utf8').length >= 0, id + ' missing artifact: ' + path);
    }
  }
  assert.equal(ids.size, dataRows.length, 'duplicate or malformed invariant IDs');
});
