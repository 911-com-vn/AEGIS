// tests/integration/dispatch_plan_test.mjs
//
// Binds the interceptor TABLE to what the daemon actually RUNS.
//
// Why this file exists. interceptor_matrix_test.mjs asserts that
// selectInterceptor(engine) agrees with docs/architecture/interceptor-matrix.md.
// That test was green while the daemon ran the wrapper strategy for EVERY
// engine, because nothing ever called selectInterceptor at all: the matrix
// claimed `hook` for claude and `proxy` for codex, the test confirmed the
// table matched the document, and the behaviour on the wire was the opposite.
//
// A contract that binds table-to-document is worth having, but it cannot catch
// a runtime that ignores both. These tests bind table-to-runtime.
//
// Run: node --test tests/integration/dispatch_plan_test.mjs

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync, mkdtempSync, writeFileSync, mkdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { dirname } from 'node:path';

import { selectInterceptor, planDispatch, DEPLOYED_STRATEGIES } from '../../node-daemon/interceptors/select.mjs';
import { ENGINES } from '../../node-daemon/executors/engine_matrix.mjs';
import { syncClaudeStaging, mergeClaudeHooks, hasAegisHooks, AEGIS_HOOK_MARKER } from '../../node-daemon/claude_staging.mjs';

const here = dirname(fileURLToPath(import.meta.url));
const REPO = join(here, '..', '..');

test('every engine in the canonical table has a dispatch plan', () => {
  // An engine with no plan entry would silently fall through to the default
  // branch of selectInterceptor; this makes that a test failure instead.
  for (const engine of Object.keys(ENGINES)) {
    const plan = planDispatch(engine);
    assert.ok(plan.strategy, engine + ' produced no strategy');
    assert.ok(DEPLOYED_STRATEGIES.has(plan.strategy), engine + ' planned an undeployed strategy ' + plan.strategy);
  }
});

test('an unknown engine still gets a usable plan', () => {
  const plan = planDispatch('no-such-engine');
  assert.equal(plan.strategy, 'wrapper');
  assert.equal(plan.deployed, true);
});

test('THE REGRESSION: an undeployed strategy falls back and forwards NO env', () => {
  // codex declares proxy. Nothing runs a proxy (startProxy has no production
  // caller) and PROXY_URL is 127.0.0.1, which inside a container is the
  // container itself. Forwarding that env would turn a working engine into one
  // that fails every model call - so the plan must drop it, not just ignore it.
  const declared = selectInterceptor('codex');
  assert.equal(declared.strategy, 'proxy');
  assert.ok(!DEPLOYED_STRATEGIES.has('proxy'));

  const plan = planDispatch('codex');
  assert.equal(plan.strategy, 'wrapper');
  assert.equal(plan.declaredStrategy, 'proxy');
  assert.equal(plan.deployed, false);
  assert.equal(plan.fallback, 'proxy');
  assert.deepEqual(plan.env, {}, 'an undeployed strategy env must not be forwarded');
  assert.ok(!('OPENAI_BASE_URL' in plan.env), 'codex must not be pointed at a proxy that is not running');
});

test('claude plans the hook strategy, and it is deployed', () => {
  const plan = planDispatch('claude');
  assert.equal(plan.strategy, 'hook');
  assert.equal(plan.deployed, true);
  assert.equal(plan.fallback, null);
});

test('a fallback plan explains itself and names the engine', () => {
  const plan = planDispatch('qodercli');
  assert.ok(plan.note, 'a silent fallback is the bug this file exists to prevent');
  assert.match(plan.note, /qodercli/);
  assert.match(plan.note, /proxy/);
});

test('the daemon actually consults the plan', () => {
  // Source-level on purpose. The daemon is a script with process-level side
  // effects, so there is no in-process seam to assert against. What this
  // catches is the exact regression that happened: the wiring being deleted
  // while every table test stays green.
  const src = readFileSync(join(REPO, 'node-daemon', 'daemon.mjs'), 'utf8');
  assert.match(src, /from '\.\/interceptors\/select\.mjs'/, 'daemon.mjs no longer imports the strategy table');
  assert.match(src, /planDispatch\(engine\)/, 'daemon.mjs no longer derives its plan from the engine');
  assert.match(src, /plan\.fallback/, 'daemon.mjs no longer reports an undeployed strategy');
  assert.match(src, /syncClaudeStaging\(\{[^}]*plan/, 'staging is not given the plan, so hooks cannot follow the strategy');
});

// --- staging behaviour: the half that was missing entirely ---

function freshEnv(t, hostSettings) {
  const root = mkdtempSync(join(tmpdir(), 'aegis-plan-'));
  const home = join(root, 'home');
  const stage = join(root, 'stage');
  mkdirSync(home, { recursive: true });
  if (hostSettings !== undefined) {
    writeFileSync(join(home, 'settings.json'), JSON.stringify(hostSettings, null, 2));
  }
  t.after(() => rmSync(root, { recursive: true, force: true }));
  return { env: { AEGIS_CLAUDE_HOST_HOME: home, AEGIS_CLAUDE_STAGE: stage, AEGIS_CONTAINER_MCP: '{}' }, home, stage };
}

test('staging installs hooks for an engine whose plan is hook', (t) => {
  const { env, stage } = freshEnv(t, { model: 'x' });
  const res = syncClaudeStaging({ env, engine: 'claude' });
  assert.equal(res.hooks, true);
  assert.equal(res.strategy, 'hook');
  const staged = JSON.parse(readFileSync(join(stage, 'settings.json'), 'utf8'));
  assert.ok(hasAegisHooks(staged), 'the hook strategy was planned but no hooks were staged');
  assert.equal(staged.model, 'x', 'host settings must survive the merge');
});

test('staging does NOT install hooks for an engine that fell back', (t) => {
  const { env, stage } = freshEnv(t, {});
  const res = syncClaudeStaging({ env, engine: 'codex' });
  assert.equal(res.hooks, false);
  assert.equal(res.strategy, 'wrapper');
  const staged = JSON.parse(readFileSync(join(stage, 'settings.json'), 'utf8'));
  assert.ok(!hasAegisHooks(staged), 'hooks were staged for an engine not running the hook strategy');
});

test('staging writes settings.json even when the host has none', (t) => {
  // The file is bind-mounted. Docker creates a DIRECTORY for a missing mount
  // source, and Claude would read that directory as its settings - so every
  // setting, hooks included, would be silently absent.
  const { env, stage } = freshEnv(t, undefined);
  syncClaudeStaging({ env, engine: 'claude' });
  const staged = JSON.parse(readFileSync(join(stage, 'settings.json'), 'utf8'));
  assert.ok(hasAegisHooks(staged));
});

test('mergeClaudeHooks preserves user hooks and is idempotent', () => {
  const userHook = { hooks: [{ type: 'command', command: 'echo mine' }] };
  const base = { hooks: { UserPromptSubmit: [userHook], PreToolUse: [userHook] } };

  const once = mergeClaudeHooks(base);
  const twice = mergeClaudeHooks(once);

  // The user's own hook survives, in both events.
  assert.ok(once.hooks.UserPromptSubmit.some((g) => g.hooks[0].command === 'echo mine'));
  assert.deepEqual(once.hooks.PreToolUse, [userHook], 'an unrelated event must be untouched');
  // Re-syncing every dispatch must not grow the file.
  assert.deepEqual(twice, once, 'merge is not idempotent: staging would grow a duplicate per run');
  // The input object is not mutated.
  assert.deepEqual(base.hooks.UserPromptSubmit, [userHook]);
});

test('mergeClaudeHooks points at a path that exists INSIDE the container', () => {
  // A host absolute path would be meaningless in the container and the hook
  // would silently never fire.
  const out = mergeClaudeHooks({});
  const cmds = Object.values(out.hooks).flat().flatMap((g) => g.hooks.map((h) => h.command));
  assert.ok(cmds.length >= 2);
  for (const c of cmds) {
    assert.ok(c.includes(AEGIS_HOOK_MARKER), c + ' is not an AEGIS hook');
    assert.ok(c.startsWith('node /app/'), c + ' must reference the container path, not a host path');
  }
});

test("the daemon gates dispatch on the preflight gate", () => {
  // Same class of regression the other binding tests exist for: the module can be
  // perfect while the daemon never consults it. Source-level assertion because
  // the daemon is a script with process-side effects.
  const src = readFileSync(join(REPO, 'node-daemon', 'daemon.mjs'), 'utf8');
  assert.match(src, /preflightDispatch\(engine[,)]/, 'daemon.mjs no longer runs the preflight gate');
  assert.match(src, /imagePresent: dockerImagePresent/, 'the container image probe is not wired');
  assert.ok(src.includes("emitEnv('failed', { status: 'FAILED', error: preflight.error"), 'a failed preflight is not reported as a failed run event');
  assert.match(src, /function dockerImagePresent/, 'the image probe itself is missing');
});

test("the daemon can mint an event_id ULID (regression: ULID_ALPH was once deleted, crashing the first emit)", () => {
  // A real E2E dispatch caught this: makeUlid referenced a const that a prior
  // edit had accidentally removed, so the daemon threw ReferenceError on the
  // very first event it emitted. Syntax checks and module tests never run the
  // daemon script's emit path, so only a live dispatch exposed it.
  const src = readFileSync(join(REPO, 'node-daemon', 'daemon.mjs'), 'utf8');
  assert.ok(/const ULID_ALPH = '0123456789ABCDEFGHJKMNPQRSTVWXYZ'/.test(src), 'ULID_ALPH is missing - the daemon throws ReferenceError on the first emitted event');
  assert.ok(src.includes("event_id: 'evt_' + makeUlid()"), 'the envelope no longer stamps event_id with a makeUlid() ULID');
});
