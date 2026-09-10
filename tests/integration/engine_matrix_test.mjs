// tests/integration/engine_matrix_test.mjs
//
// Test-enforced contract: node-daemon/executors/engine_matrix.mjs is the source
// of truth, and docs/architecture/engine-provider-matrix.md is its
// human-readable mirror. This test fails when the two drift — the same
// guarantee tests/integration/interceptor_matrix_test.mjs gives for the
// interceptor matrix.
//
// Run: node --test tests/integration/engine_matrix_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { fileURLToPath } from 'node:url';
import { dirname, join } from 'node:path';

import {
  ENGINES,
  PLACEMENTS,
  CONTAINER_ENGINES,
  DEFAULT_ENGINE,
  engineCommand,
  runsInContainer,
} from '../../node-daemon/executors/engine_matrix.mjs';
import { buildCodingAgentCommand } from '../../node-daemon/executors/coding_agent.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const DOC = join(here, '..', '..', 'docs', 'architecture', 'engine-provider-matrix.md');
const doc = readFileSync(DOC, 'utf8');

/** Split a markdown table row into trimmed cells. */
function cells(line) {
  return line.split('|').slice(1, -1).map((c) => c.trim());
}

/** Rows of the first markdown table inside a `## <heading>` section. */
function tableRows(sectionHeading) {
  const start = doc.indexOf(sectionHeading);
  assert.notEqual(start, -1, `doc is missing section: ${sectionHeading}`);
  const rest = doc.slice(start + sectionHeading.length);
  const end = rest.indexOf('\n## ');
  const body = end === -1 ? rest : rest.slice(0, end);
  return body
    .split('\n')
    .filter((l) => l.trim().startsWith('|'))
    .map(cells)
    .filter((c) => c.length > 0 && !/^-+$/.test(c[0]) && c[0] !== 'engine');
}

test('matrix module is internally well-formed', () => {
  for (const [name, spec] of Object.entries(ENGINES)) {
    assert.ok(PLACEMENTS.includes(spec.placement), `${name}: bad placement ${spec.placement}`);
    assert.ok(Array.isArray(spec.authEnv), `${name}: authEnv must be an array`);
    assert.ok(Array.isArray(spec.freshArgs), `${name}: freshArgs must be an array`);
    assert.ok(Array.isArray(spec.resumePrefix), `${name}: resumePrefix must be an array`);
    assert.ok(Array.isArray(spec.resumeSuffix), `${name}: resumeSuffix must be an array`);
    if (spec.placement === 'api') {
      assert.equal(spec.command, '', `${name}: an api engine has no CLI command`);
    } else {
      assert.ok(spec.command, `${name}: placement ${spec.placement} needs a command`);
      assert.ok(spec.freshArgs.length > 0, `${name}: CLI engine needs freshArgs`);
      assert.ok(spec.resumePrefix.length > 0, `${name}: CLI engine needs resumePrefix`);
    }
  }
  assert.ok(ENGINES[DEFAULT_ENGINE], 'DEFAULT_ENGINE must exist in ENGINES');
  for (const name of CONTAINER_ENGINES) {
    assert.equal(ENGINES[name]?.placement, 'container', `${name}: listed as container but placement differs`);
  }
});

test('every container engine has a placement of container and vice versa', () => {
  const derived = Object.entries(ENGINES)
    .filter(([, s]) => s.placement === 'container')
    .map(([n]) => n)
    .sort();
  assert.deepEqual([...CONTAINER_ENGINES].sort(), derived);
});

test('runsInContainer agrees with the placement field', () => {
  for (const [name, spec] of Object.entries(ENGINES)) {
    assert.equal(runsInContainer(name), spec.placement === 'container', name);
  }
  assert.equal(runsInContainer('no-such-engine'), ENGINES[DEFAULT_ENGINE].placement === 'container');
});

test('doc §1 matrix matches ENGINES (placement, provider, wire API, env)', () => {
  const rows = tableRows('## 1. Ma trận');
  const byEngine = new Map(rows.map((c) => [c[0], c]));

  for (const [name, spec] of Object.entries(ENGINES)) {
    const row = byEngine.get(name);
    assert.ok(row, `doc §1 is missing a row for engine "${name}"`);
    assert.equal(row[1], spec.placement, `${name}: placement`);
    assert.equal(row[2], spec.provider, `${name}: provider`);
    assert.equal(row[3], spec.wireApi, `${name}: wireApi`);
    const documented = row[4] === '—' ? [] : row[4].split(',').map((s) => s.trim()).filter(Boolean);
    assert.deepEqual(documented.sort(), [...spec.authEnv].sort(), `${name}: authEnv`);
  }

  for (const name of byEngine.keys()) {
    assert.ok(ENGINES[name], `doc §1 documents unknown engine "${name}"`);
  }
});

test('doc §2 session table covers every engine with the matrix flags', () => {
  const rows = tableRows('## 2. Phiên làm việc');
  const byEngine = new Map(rows.map((c) => [c[0], c]));

  for (const [name, spec] of Object.entries(ENGINES)) {
    const row = byEngine.get(name);
    assert.ok(row, `doc §2 is missing a row for engine "${name}"`);
    if (spec.placement === 'api') continue; // no CLI argv to mirror
    for (const flag of spec.freshArgs) {
      assert.ok(row[1].includes(flag), `${name}: fresh cell must contain ${flag}`);
    }
    for (const flag of spec.resumePrefix) {
      assert.ok(row[2].includes(flag), `${name}: resume cell must contain ${flag}`);
    }
    for (const flag of spec.resumeSuffix) {
      assert.ok(row[2].includes(flag), `${name}: resume cell must contain ${flag}`);
    }
  }
});

test('engineCommand builds fresh and resumed argv exactly', () => {
  assert.deepEqual(engineCommand('claude', 'hi', ''), { command: 'claude', args: ['-p', '--continue', 'hi'] });
  assert.deepEqual(engineCommand('claude', 'hi', 'ses_x'), { command: 'claude', args: ['-p', '--resume', 'ses_x', 'hi'] });
  assert.deepEqual(engineCommand('codex', 'hi', ''), { command: 'codex', args: ['exec', 'resume', '--last', 'hi'] });
  assert.deepEqual(engineCommand('codex', 'hi', 'ses_x'), { command: 'codex', args: ['exec', 'resume', 'ses_x', 'hi'] });
  assert.deepEqual(engineCommand('agy', 'hi', ''), { command: 'agy', args: ['--continue', '-p', 'hi'] });
  assert.deepEqual(engineCommand('agy', 'hi', 'ses_x'), { command: 'agy', args: ['--conversation', 'ses_x', '-p', 'hi'] });
  assert.deepEqual(engineCommand('qodercli', 'hi', 'ses_x'), { command: 'qodercli', args: ['-p', '--resume', 'ses_x', 'hi'] });
  // unknown engine degrades to the default engine's argv
  assert.deepEqual(engineCommand('bogus', 'hi', ''), engineCommand(DEFAULT_ENGINE, 'hi', ''));
});

test('buildCodingAgentCommand delegates to the matrix (no second switch to drift)', () => {
  for (const name of Object.keys(ENGINES)) {
    assert.deepEqual(
      buildCodingAgentCommand(name, 'p', ''),
      engineCommand(name, 'p', ''),
      `${name}: fresh argv diverged`,
    );
    assert.deepEqual(
      buildCodingAgentCommand(name, 'p', 'ses_1'),
      engineCommand(name, 'p', 'ses_1'),
      `${name}: resume argv diverged`,
    );
  }
});

test('container engines are the ones the daemon may spawn in the worker image', () => {
  // Regression guard for the placement rule in lessons §1: a macOS-only CLI
  // must never be listed as a container engine.
  for (const name of ['agy', 'qodercli']) {
    assert.equal(ENGINES[name].placement, 'host', `${name} ships only as a native macOS binary`);
  }
  assert.deepEqual([...CONTAINER_ENGINES].sort(), ['claude', 'codex']);
});
