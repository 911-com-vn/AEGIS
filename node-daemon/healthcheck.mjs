#!/usr/bin/env node
// node-daemon/healthcheck.mjs — preflight checks for the node's execution path.
//
// Run it before starting a node, or from CI:
//     node node-daemon/healthcheck.mjs
//
// Exits 0 when every check passes and 1 otherwise. Each check reports WHAT it
// proved, so a failure is actionable without re-deriving it.
//
// Why this exists (docs/architecture/aegis-container-agent-lessons.md §3.2,
// §4.6): the two failure modes below are silent. A bind mount succeeds even
// when the container uid cannot read the file, and Docker happily creates an
// empty directory when a mount source does not exist. Both only surface later
// as "the agent has no MCP" or "the workspace is empty".

import { existsSync, statSync } from 'node:fs';
import { verifyStagingReadability } from './claude_staging.mjs';

/** @type {{name: string, ok: boolean, detail: string[], problems: string[]}[]} */
const results = [];

function run(name, fn) {
  try {
    const { detail = [], problems = [] } = fn() ?? {};
    results.push({ name, ok: problems.length === 0, detail, problems });
  } catch (err) {
    results.push({ name, ok: false, detail: [], problems: [err.message] });
  }
}

// 1. The container uid must be able to read the staged Claude config.
run('claude-staging-readable', () => {
  const { ok, problems, checked } = verifyStagingReadability();
  return { detail: checked.map((p) => `readable-by-10001: ${p}`), problems: ok ? [] : problems };
});

// 2. The workspace source must exist — Docker creates an empty dir otherwise.
run('workspace-source-exists', () => {
  const src = process.env.AEGIS_WORKSPACE_SRC || process.cwd();
  if (!existsSync(src)) return { problems: [`workspace source does not exist: ${src}`] };
  if (!statSync(src).isDirectory()) return { problems: [`workspace source is not a directory: ${src}`] };
  return { detail: [`workspace source: ${src}`] };
});

const failed = results.filter((r) => !r.ok);

for (const r of results) {
  console.log(`${r.ok ? 'PASS' : 'FAIL'}  ${r.name}`);
  for (const d of r.detail) console.log(`        ${d}`);
  for (const p of r.problems) console.log(`        ! ${p}`);
}

if (failed.length > 0) {
  console.log(`\nhealthcheck: ${failed.length}/${results.length} check(s) failed`);
  console.log('See docs/architecture/aegis-container-agent-lessons.md §3.2 (permissions) and §4.6 (mount sources).');
  process.exit(1);
}
console.log(`\nhealthcheck: all ${results.length} checks passed`);
