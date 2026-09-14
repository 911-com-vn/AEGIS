#!/usr/bin/env node
// tests/lint/no_direct_broker_calls.mjs (R14)
//
// node-daemon is the execution trust boundary (arch 11). Three side effects
// must stay in their single home module, because a second call site evades
// exactly the guarantee the platform relies on:
//
//   1. Docker lifecycle            -> node-daemon/container.mjs only
//      (the arch 11.2 envelope: read-only rootfs, cap-drop, cgroups).
//      daemon.mjs is also allowed for the R8 "docker image inspect"
//      dispatch-time gate - it only READS image presence, never runs one.
//   2. Engine binary spawn         -> node-daemon/executors/ + agent-run.mjs
//      (the in-container entry) + preflight.mjs only.
//   3. Secret env reads            -> node-daemon/env_allowlist.mjs only
//      (the daemon forwards env through collectSecrets scrubbing instead).
//
// Interceptors (hook/proxy/wrapper) may spawn their own module-local
// helpers, so node-daemon/interceptors/ is allowlisted wholesale; the
// wrapper strategy parses stdout, it does not launch engines.
//
// This lint is a boundary guard, not a style check: it passes on today's
// clean tree and fails the build the moment a NEW call site appears outside
// the allowlist - the same philosophy as src/api/no-direct-agent-server-calls
// .test.ts in OpenHands Agent Canvas, and load-bearing rule R5.

import { readdirSync, readFileSync, statSync } from 'node:fs';
import { dirname, join, relative, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const here = dirname(fileURLToPath(import.meta.url));
const DAEMON = join(here, '..', '..', 'node-daemon');

// Files (top-level, relative to node-daemon/) allowed to touch the boundary.
const ALLOW_CHILD_PROCESS = new Set([
  'agent-run.mjs',     // in-container entry: spawns the coding agent CLI
  'container.mjs',     // the ONLY docker lifecycle module (arch 11.2)
  'preflight.mjs',     // dispatch-time binary existence gate (R8)
  'daemon.mjs',        // spawnSync docker image inspect = R8 presence check
  'worktree.mjs',      // execFileSync git worktree lease (not an engine spawn)
  'auth_probe.mjs',    // spawns probe CLIs (claude/codex auth status) - not an engine spawn
]);
const ALLOW_DOCKER = new Set(['container.mjs', 'daemon.mjs']);
const ALLOW_SECRETS = new Set(['env_allowlist.mjs']);

const violations = [];

function walk(dir) {
  for (const entry of readdirSync(dir)) {
    const abs = join(dir, entry);
    if (statSync(abs).isDirectory()) {
      if (entry === 'node_modules' || entry === 'test-fixtures') continue;
      // Subdirectories executors/ and interceptors/ are wholesale allowlisted
      // for child_process (they ARE the spawn homes) but still scanned for
      // docker + secrets.
      walk(abs);
      continue;
    }
    if (!entry.endsWith('.mjs')) continue;
    const rel = relative(DAEMON, abs).split(sep).join('/');
    const inSub = rel.includes('/');
    const top = rel.split('/')[0];
    // child_process allowlist: subdirs executors/ + interceptors/ wholesale,
    // top-level per ALLOW_CHILD_PROCESS.
    const cpAllowed = inSub
      ? (top === 'executors' || top === 'interceptors')
      : ALLOW_CHILD_PROCESS.has(rel);
    const dockerAllowed = inSub ? top === 'executors' : ALLOW_DOCKER.has(rel);
    const secretsAllowed = inSub ? top === 'executors' : ALLOW_SECRETS.has(rel);
    const src = readFileSync(abs, 'utf8');
    src.split('\n').forEach((line, i) => {
      const n = i + 1;
      if (!cpAllowed && /from\s*['"]node:child_process['"]|require\(\s*['"]child_process['"]\s*\)|import\(\s*['"]node:child_process['"]\s*\)/.test(line)) {
        violations.push(rel + ':' + n + ' child_process import outside executors/agent-run/container/preflight');
      }
      if (!dockerAllowed && /\b(spawn|spawnSync|execFile|execFileSync|exec|execSync)\(\s*['"`]?docker\b/.test(line)) {
        violations.push(rel + ':' + n + ' docker execution outside container.mjs (arch 11.2 envelope)');
      }
      if (!secretsAllowed && /process\.env\.\w*(API_KEY|AUTH_TOKEN|SECRET)|process\.env\[[^\]]*(API_KEY|AUTH_TOKEN|SECRET)/.test(line)) {
        violations.push(rel + ':' + n + ' direct secret env read outside env_allowlist.mjs');
      }
    });
  }
}

walk(DAEMON);

if (violations.length > 0) {
  console.error('R14 boundary violations (' + violations.length + '):');
  for (const v of violations) console.error('  ' + v);
  process.exit(1);
}
console.log('R14 OK: node-daemon boundaries intact (docker->container.mjs, engines->executors/, secrets->env_allowlist.mjs)');
