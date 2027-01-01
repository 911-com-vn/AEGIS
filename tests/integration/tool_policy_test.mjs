// tests/integration/tool_policy_test.mjs - the AllowedTools/DisallowedTools
// policy gateway (AO item 6). Verifies the CLI flags are translated for engines
// that support them and that a restricted profile FAILS CLOSED for engines that
// cannot enforce it - it never silently runs unrestricted.
//
// Run: node --test tests/integration/tool_policy_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

import {
  RESTRICTED_PROFILES,
  policyForProfile,
  resolveEnginePolicy,
} from '../../node-daemon/tool_policy.mjs';
import { ENGINES } from '../../node-daemon/executors/engine_matrix.mjs';

test('a non-restricted policy passes nothing', () => {
  const r = resolveEnginePolicy('claude', null);
  assert.equal(r.ok, true);
  assert.deepEqual(r.args, []);
});

test('claude translates disallowed tools to CLI args (verified --disallowedTools flag)', () => {
  const policy = policyForProfile('readonly', { AEGIS_READONLY_DISALLOWED_TOOLS: 'Edit,Write,MultiEdit' });
  const r = resolveEnginePolicy('claude', policy);
  assert.equal(r.ok, true);
  assert.deepEqual(r.args, ['--disallowedTools', 'Edit', 'Write', 'MultiEdit']);
});

test('a custom tool list is honoured via env', () => {
  const policy = policyForProfile('readonly', { AEGIS_READONLY_DISALLOWED_TOOLS: 'Bash,Edit' });
  const r = resolveEnginePolicy('claude', policy);
  assert.deepEqual(r.args, ['--disallowedTools', 'Bash', 'Edit']);
});

test('codex translates to a sandbox mode (verified --sandbox flag)', () => {
  const policy = policyForProfile('readonly');
  const r = resolveEnginePolicy('codex', policy);
  assert.equal(r.ok, true);
  assert.deepEqual(r.args, ['--sandbox', 'read-only']);
});

test('THE FAIL-CLOSED RULE: an engine without a verified mechanism is refused', () => {
  const policy = policyForProfile('readonly');
  for (const engine of Object.keys(ENGINES)) {
    // capability is read from the engine MATRIX now (item 7); engines with a
    // native restriction are claude/codex, the rest must be refused.
    if (ENGINES[engine].capabilities.toolRestriction !== 'none') continue;
    const r = resolveEnginePolicy(engine, policy);
    assert.equal(r.ok, false, engine + ' must be refused under a restricted profile');
    assert.ok(r.reason.includes('refusing to run it unrestricted'), engine + ' reason lost the fail-closed invariant');
  }
});

test('the readonly profile maps to a real policy; others do not', () => {
  assert.ok(RESTRICTED_PROFILES.has('readonly'));
  const p = policyForProfile('readonly');
  assert.ok(p);
  assert.equal(p.sandbox, 'read-only');
  assert.ok(p.disallowedTools.length > 0);
  assert.equal(policyForProfile('default'), null);
  assert.equal(policyForProfile(undefined), null);
  assert.equal(policyForProfile(''), null);
});

test('every engine in the canonical table is handled consistently', () => {
  for (const engine of Object.keys(ENGINES)) {
    const plain = resolveEnginePolicy(engine, null);
    assert.equal(plain.ok, true, engine + ' must pass when not restricted');
    const restricted = resolveEnginePolicy(engine, policyForProfile('readonly'));
    if (ENGINES[engine].capabilities.toolRestriction !== 'none') assert.equal(restricted.ok, true, engine);
    else assert.equal(restricted.ok, false, engine);
  }
});

test('the daemon gates dispatch on the tool policy (source binding)', () => {
  // Same class of regression the other binding tests exist for: the policy
  // module can be perfect while the daemon ignores it. Source-level assertion
  // because the daemon is a script with process-side effects.
  const src = readFileSync(join(import.meta.dirname, '..', '..', 'node-daemon', 'daemon.mjs'), 'utf8');
  assert.ok(src.includes('policyForProfile(toolProfile, process.env)'), 'the daemon does not derive a tool policy from the profile');
  assert.ok(src.includes('resolveEnginePolicy(engine, toolPolicy)'), 'the daemon does not resolve the policy for the engine');
  assert.ok(src.includes('tool_policy: { profile: toolProfile, engine }'), 'a failed policy is not reported as a run.failed event');
  assert.ok(src.includes('AEGIS_TOOL_ARGS'), 'the container path does not receive the tool policy');
  assert.ok(
    src.includes('toolArgs: toolPlan.args') || (src.includes('toolArgs: effectiveHostToolArgs') && src.includes('...toolPlan.args')),
    'the host path does not receive the tool policy',
  );
});
