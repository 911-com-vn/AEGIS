// node-daemon/preflight.mjs — fail the dispatch BEFORE the runtime exists,
// when an engine binary or the worker image is missing.
//
// Adopted from Agent Orchestrator: `ErrAgentBinaryNotFound` is returned before
// creating the runtime, so a missing CLI does not silently launch into an empty
// terminal pane. AEGIS discovered the hard way (lessons 3, item 4) that
// `npm install -g` can ship no binary at all and `npx` can be swallowed by
// --read-only; until now the daemon only found out AFTER spawning, minutes into
// a run that then failed confusingly.
//
// What is checked depends on placement, from the canonical engine table:
//   - host     : the CLI binary must resolve on PATH.
//   - container: the worker IMAGE must exist locally. Verifying the binary
//                INSIDE the image needs a `docker run` per dispatch, which is
//                too expensive; the deep check is verify-mcp-bins.sh in CI. The
//                cheap correct gate is image presence, which also catches the
//                "image not built" failure class.
//   - api      : nothing to check - there is no binary.
//
// Fail-open knob: AEGIS_PREFLIGHT_DISABLED=1 skips everything.

import { statSync } from 'node:fs';
import { delimiter, extname, join } from 'node:path';
import { ENGINES, DEFAULT_ENGINE } from './executors/engine_matrix.mjs';

/** True when an env var is set to a truthy value. */
function on(v) {
  return v === '1' || v === 'true' || v === 'yes';
}

/**
 * Build a host-binary resolver from the env PATH. Pure and testable: it only
 * stats filesystem paths, it never spawns a process.
 * @param {Record<string,string|undefined>} [env]
 * @returns {(binary: string) => string|null} absolute path or null
 */
export function hostBinaryResolver(env = process.env) {
  const pathVal = env.PATH || env.Path || '';
  const sep = process.platform === 'win32' ? delimiter : ':';
  const dirs = pathVal.split(sep).filter(Boolean);
  const exts = process.platform === 'win32'
    ? (env.PATHEXT || '.COM;.EXE;.BAT;.CMD').split(';').filter(Boolean)
    : [''];
  return (binary) => {
    const candidates = process.platform === 'win32' && !extname(binary)
      ? [binary, ...exts.map((e) => binary + e.toLowerCase()), ...exts.map((e) => binary + e)]
      : [binary];
    for (const dir of dirs) {
      for (const name of candidates) {
        const full = join(dir, name);
        try {
          const st = statSync(full);
          if (!st.isFile()) continue;
          if (process.platform === 'win32' || (st.mode & 0o111)) return full;
        } catch { /* next */ }
      }
    }
    return null;
  };
}

/**
 * Preflight an engine that runs as a host CLI (agy, qodercli).
 * @returns {{ok: boolean, checks: object[]}}
 */
function preflightHost(spec, resolveBin, checks) {
  const binary = spec.command;
  if (!binary) return { ok: false, checks };
  const resolved = resolveBin(binary);
  checks.push({ kind: 'host_binary', binary, ok: !!resolved, ...(resolved ? { resolved } : {}) });
  return { ok: !!resolved, checks };
}

/**
 * Preflight an engine that runs inside the worker container (claude, codex).
 * @returns {{ok: boolean, checks: object[]}}
 */
function preflightContainer(image, imagePresent, checks) {
  const present = imagePresent(image);
  checks.push({ kind: 'image', image, ok: present });
  return { ok: present, checks };
}

/**
 * The dispatch-time gate. Pure: every external probe (PATH lookup, image
 * presence) is injected so tests never touch a real filesystem or Docker.
 *
 * @param {string} engine
 * @param {{env?: object, image?: string, resolveBin?: (string)=>string|null,
 *          imagePresent?: (string)=>boolean}} [ctx]
 * @returns {{ok: boolean, skipped?: boolean, placement?: string, error?: string, checks: object[]}}
 */
export function preflightDispatch(engine, ctx = {}) {
  const env = ctx.env || process.env;
  const spec = ENGINES[engine] ?? ENGINES[DEFAULT_ENGINE];
  const placement = spec.placement;
  const checks = [];
  if (on(env.AEGIS_PREFLIGHT_DISABLED)) {
    return { ok: true, skipped: true, placement, checks };
  }
  switch (placement) {
    case 'host': {
      const resolve = ctx.resolveBin || hostBinaryResolver(env);
      const r = preflightHost(spec, resolve, checks);
      if (!r.ok) {
        return { ok: false, placement, error: `preflight: engine "${engine}" needs "${spec.command}" on PATH but it could not be resolved`, checks: r.checks };
      }
      return { ok: true, placement, checks: r.checks };
    }
    case 'container': {
      const image = ctx.image || env.AEGIS_WORKER_IMAGE || 'company/aegis-worker:v2.0';
      if (!ctx.imagePresent) {
        return { ok: false, placement, error: 'preflight: container engine needs a ctx.imagePresent probe that was not supplied', checks };
      }
      const r = preflightContainer(image, ctx.imagePresent, checks);
      if (!r.ok) {
        return { ok: false, placement, error: `preflight: worker image "${image}" is not present locally and engine "${engine}" needs it`, checks: r.checks };
      }
      return { ok: true, placement, checks: r.checks };
    }
    default:
      // api (deepseek): no binary, nothing to gate.
      return { ok: true, placement, checks };
  }
}

// F17-Δ6 #81: Infer required CLI tools from repository manifests
// (adapted from Orca `environment-doctor/repo-tool-requirements.ts`).
const REPO_MARKER_TOOLS = [
  { file: 'Cargo.toml', command: 'cargo' },
  { file: 'go.mod', command: 'go' },
  { file: 'uv.lock', command: 'uv' },
  { file: 'Gemfile', command: 'bundle' },
];

export function inferRepoToolRequirements(fileExists, platform = process.platform) {
  const reqs = [];
  const add = (command, reason) => {
    if (!reqs.some((r) => r.command === command)) reqs.push({ command, reason });
  };
  if (fileExists('pnpm-lock.yaml')) {
    add('node', 'package.json');
    add('pnpm', 'pnpm-lock.yaml');
  } else if (fileExists('yarn.lock')) {
    add('node', 'package.json');
    add('yarn', 'yarn.lock');
  } else if (fileExists('bun.lockb') || fileExists('bun.lock')) {
    add('bun', 'bun.lock');
  } else if (fileExists('package.json')) {
    add('node', 'package.json');
    add('npm', 'package.json');
  }
  for (const m of REPO_MARKER_TOOLS) {
    if (fileExists(m.file)) add(m.command, m.file);
  }
  if (!reqs.some((r) => r.command === 'uv')) {
    for (const py of ['pyproject.toml', 'requirements.txt']) {
      if (fileExists(py)) {
        add(platform === 'win32' ? 'python' : 'python3', py);
        break;
      }
    }
  }
  return reqs;
}
