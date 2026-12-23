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
  supportsModel,
  supportsEffort,
  modelArgs,
  effortArgs,
  REASONING_LEVELS,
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

test('model/effort selector support matches the matrix (F17 §8.1)', () => {
  for (const [name, spec] of Object.entries(ENGINES)) {
    assert.ok('modelArgs' in spec, `${name}: missing modelArgs`);
    assert.ok('effortArgs' in spec, `${name}: missing effortArgs`);
    const supports = spec.modelArgs === 'api' || Array.isArray(spec.modelArgs);
    assert.equal(supportsModel(name), supports, `${name}: supportsModel`);
    assert.equal(supportsEffort(name), Array.isArray(spec.effortArgs), `${name}: supportsEffort`);
  }
  assert.equal(supportsModel('claude'), true);
  assert.equal(supportsModel('codex'), true);
  assert.equal(supportsModel('agy'), true);
  assert.equal(supportsModel('deepseek'), true);
  assert.equal(supportsEffort('deepseek'), false);
  for (const name of ['mock', 'acp', 'qodercli']) {
    assert.equal(supportsModel(name), false, `${name} must refuse model selector`);
    assert.equal(supportsEffort(name), false, `${name} must refuse effort selector`);
  }
});

test('modelArgs/effortArgs build the verified argv and refuse unsupported engines', () => {
  assert.deepEqual(modelArgs('claude', 'claude-sonnet-4-6'), ['--model', 'claude-sonnet-4-6']);
  assert.deepEqual(modelArgs('codex', 'gpt-5-codex'), ['-m', 'gpt-5-codex']);
  assert.deepEqual(modelArgs('agy', 'gemini-4-neon-low'), ['--model', 'gemini-4-neon-low']);
  assert.deepEqual(modelArgs('deepseek', 'deepseek-flash'), [], 'deepseek model rides the API body');
  assert.deepEqual(effortArgs('claude', 'high'), ['--effort', 'high']);
  assert.deepEqual(effortArgs('codex', 'medium'), ['-c', 'model_reasoning_effort=medium']);
  assert.deepEqual(effortArgs('agy', 'high'), ['--effort', 'high']);
  assert.deepEqual(modelArgs('claude', ''), []);
  assert.deepEqual(effortArgs('codex', undefined), []);
  for (const name of ['mock', 'acp', 'qodercli']) {
    assert.throws(() => modelArgs(name, 'm1'), /no verified model selector/, name);
    assert.throws(() => effortArgs(name, 'high'), /no verified reasoning-effort selector/, name);
  }
  assert.throws(() => modelArgs('claude', 'bad model'), /invalid model id/);
  assert.throws(() => effortArgs('claude', 'turbo'), /invalid reasoning level/);
  assert.deepEqual([...REASONING_LEVELS], ['low', 'medium', 'high']);
});

test('engineCommand + buildCodingAgentCommand thread model/effort before the prompt', () => {
  // No opts => byte-for-byte legacy argv (regression guard).
  assert.deepEqual(engineCommand('claude', 'hi', ''), { command: 'claude', args: ['-p', '--continue', 'hi'] });
  assert.deepEqual(
    engineCommand('claude', 'hi', '', { model: 'claude-sonnet-4-6', reasoningLevel: 'high' }),
    { command: 'claude', args: ['-p', '--continue', '--model', 'claude-sonnet-4-6', '--effort', 'high', 'hi'] },
  );
  assert.deepEqual(
    engineCommand('claude', 'hi', 'ses_x', { model: 'm', reasoningLevel: 'low' }),
    { command: 'claude', args: ['-p', '--resume', 'ses_x', '--model', 'm', '--effort', 'low', 'hi'] },
  );
  assert.deepEqual(
    engineCommand('codex', 'hi', '', { model: 'gpt-5-codex', reasoningLevel: 'medium' }),
    { command: 'codex', args: ['exec', 'resume', '--last', '-m', 'gpt-5-codex', '-c', 'model_reasoning_effort=medium', 'hi'] },
  );
  assert.deepEqual(
    engineCommand('agy', 'hi', '', { model: 'gemini-4-neon-low', reasoningLevel: 'low' }),
    { command: 'agy', args: ['--continue', '--model', 'gemini-4-neon-low', '--effort', 'low', '-p', 'hi'] },
  );
  assert.deepEqual(
    engineCommand('agy', 'hi', 'ses_1', { model: 'gemini-4-neon-high' }),
    { command: 'agy', args: ['--conversation', 'ses_1', '--model', 'gemini-4-neon-high', '-p', 'hi'] },
  );
  assert.deepEqual(
    buildCodingAgentCommand('claude', 'p', 'ses_1', { model: 'm', reasoningLevel: 'high', args: ['--disallowedTools', 'Edit'] }),
    { command: 'claude', args: ['-p', '--resume', 'ses_1', '--model', 'm', '--effort', 'high', 'p', '--disallowedTools', 'Edit'] },
  );
  assert.throws(() => engineCommand('mock', 'hi', '', { model: 'm' }), /no verified model selector/);
});

test('doc mirrors model/effort selectors, isolation runtimes and egress broker', () => {
  const section = (heading) => {
    const start = doc.indexOf(heading);
    assert.notEqual(start, -1, `doc is missing section: ${heading}`);
    const rest = doc.slice(start + heading.length);
    const end = rest.indexOf('\n## ');
    return end === -1 ? rest : rest.slice(0, end);
  };
  const sel = section('## 9. Model & reasoning selectors');
  assert.ok(sel.includes('--model <id>'), 'doc §9 missing claude --model');
  assert.ok(sel.includes('--effort <low|medium|high>'), 'doc §9 missing claude --effort');
  assert.ok(sel.includes('-m <id>'), 'doc §9 missing codex -m');
  assert.ok(sel.includes('model_reasoning_effort=<level>'), 'doc §9 missing codex effort');
  const iso = section('## 10. Tiered isolation');
  assert.ok(iso.includes('--runtime=runsc'), 'doc §10 missing gVisor runtime');
  assert.ok(iso.includes('--runtime=kata-runtime'), 'doc §10 missing Kata runtime');
  assert.ok(iso.includes('AEGIS_SANDBOX_WARM_POOL_SIZE'), 'doc §10 missing warm pool env');
  const broker = section('## 11. External egress broker');
  assert.ok(broker.includes('AEGIS_BROKER_URL'));
  assert.ok(broker.includes('AEGIS_WORKLOAD_TOKEN'));
});
