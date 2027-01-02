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

import { existsSync, statSync, statfsSync } from 'node:fs';
import { delimiter, extname, join } from 'node:path';
import { ENGINES, DEFAULT_ENGINE, shouldUseContainer } from './executors/engine_matrix.mjs';
import { mergePathSegments } from './windows_path_merge.mjs';
import { resolveAgentExecutable } from './managed_cli_registry.mjs';
import { mapWithConcurrency } from './concurrency_wave_i.mjs';
import { memoizeSuccessful } from './system_wave_j.mjs';
import { isBlockedRuntimeVersion, meetsMinimumRuntimeVersion } from './runtime_blocklist.mjs';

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
  const rawPath = env.PATH || env.Path || '';
  const extraDirs = typeof env.AEGIS_EXTRA_BIN_DIRS === 'string'
    ? env.AEGIS_EXTRA_BIN_DIRS.split(delimiter).filter(Boolean)
    : [];
  const mergedPath = mergePathSegments(rawPath, extraDirs, { platform: process.platform });
  const sep = process.platform === 'win32' ? ';' : ':';
  const dirs = mergedPath.split(sep).filter(Boolean);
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
function preflightHost(engine, spec, resolveBin, checks, ctx = {}) {
  const binary = spec.command;
  if (!binary) return { ok: false, checks };
  const userBinaryPath = resolveBin(binary);
  const managedBinaryPath = typeof ctx.resolveManagedBin === 'function' ? ctx.resolveManagedBin(engine, binary) : ctx.managedBinaryPath;
  const resolved = resolveAgentExecutable({ agent: engine, userBinaryPath, managedBinaryPath });
  checks.push({
    kind: 'host_binary',
    binary,
    source: resolved.source,
    ok: Boolean(resolved.path),
    ...(resolved.path ? { resolved: resolved.path } : {}),
  });
  return { ok: Boolean(resolved.path), checks };
}

/**
 * Wrap an image-presence probe (e.g. `docker image inspect`) with a short
 * positive-only TTL cache. Caches ONLY `true` results so repeated container
 * dispatches skip 150-600ms synchronous Docker IPC stalls, while `false` is
 * NEVER cached so R8 fail-fast stays immediate and `docker pull` takes effect
 * on the very next dispatch.
 */
export function createCachedImageProbe(probe, { ttlMs = 60_000, maxEntries = 64, now = Date.now } = {}) {
  const cache = new Map();
  return (image) => {
    const key = String(image || '').trim();
    if (!key) return false;
    const t = now();
    const exp = cache.get(key);
    if (exp !== undefined && t < exp) {
      return true;
    }
    if (exp !== undefined) cache.delete(key);
    const ok = Boolean(probe(key));
    if (ok && ttlMs > 0) {
      if (cache.size >= maxEntries) {
        const oldest = cache.keys().next().value;
        if (oldest !== undefined) cache.delete(oldest);
      }
      cache.set(key, t + ttlMs);
    }
    return ok;
  };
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
function checkDiskFree(paths, minFreeBytes, statfsFn, checks) {
  if (!Array.isArray(paths) || paths.length === 0 || !Number.isFinite(minFreeBytes) || minFreeBytes <= 0) {
    return { ok: true, checks };
  }
  const seen = new Set();
  for (const p of paths) {
    if (typeof p !== 'string' || !p.trim() || seen.has(p)) continue;
    seen.add(p);
    let st;
    try {
      st = statfsFn(p);
    } catch {
      continue;
    }
    if (!st || typeof st.bsize !== 'number' || typeof st.bavail !== 'number') continue;
    const freeBytes = st.bsize * st.bavail;
    const ok = freeBytes >= minFreeBytes;
    checks.push({ kind: 'disk_free', path: p, freeBytes, minFreeBytes, ok });
    if (!ok) {
      const freeMb = Math.floor(freeBytes / (1024 * 1024));
      const minMb = Math.ceil(minFreeBytes / (1024 * 1024));
      return {
        ok: false,
        error: `preflight: low disk space on "${p}" (${freeMb} MiB free < ${minMb} MiB required)`,
        checks,
      };
    }
  }
  return { ok: true, checks };
}

export function preflightDispatch(engine, ctx = {}) {
  const env = ctx.env || process.env;
  const spec = ENGINES[engine] ?? ENGINES[DEFAULT_ENGINE];
  const placement = spec.placement === 'container' && !shouldUseContainer(engine, env)
    ? 'host'
    : spec.placement;
  const checks = [];
  if (on(env.AEGIS_PREFLIGHT_DISABLED)) {
    return { ok: true, skipped: true, placement, checks };
  }
  const minFreeMbRaw = ctx.minFreeMb ?? env.AEGIS_PREFLIGHT_MIN_FREE_MB;
  const minFreeMb = minFreeMbRaw !== undefined && String(minFreeMbRaw).trim() !== ''
    ? Number(minFreeMbRaw)
    : 512;
  const minFreeBytes = ctx.minFreeBytes ?? (Number.isFinite(minFreeMb) && minFreeMb > 0 ? minFreeMb * 1024 * 1024 : 0);
  if (Array.isArray(ctx.diskCheckPaths) && ctx.diskCheckPaths.length > 0) {
    const statfsFn = ctx.statfs || statfsSync;
    const disk = checkDiskFree(ctx.diskCheckPaths, minFreeBytes, statfsFn, checks);
    if (!disk.ok) {
      return { ok: false, placement, error: disk.error, checks: disk.checks };
    }
  }
  const version = ctx.version || env.AEGIS_AGENT_VERSION || '';
  if (version) {
    if (isBlockedRuntimeVersion(engine, version)) {
      checks.push({ kind: 'runtime_version', version, ok: false, reason: 'blocked' });
      return { ok: false, placement, error: `preflight: engine "${engine}" version ${version} is blocklisted`, checks };
    }
    const min = meetsMinimumRuntimeVersion(engine, version);
    if (!min.ok) {
      checks.push({ kind: 'runtime_version', version, minimum: min.minimum, ok: false, reason: 'below_minimum' });
      return { ok: false, placement, error: `preflight: engine "${engine}" version ${version} is below minimum ${min.minimum}`, checks };
    }
    checks.push({ kind: 'runtime_version', version, ok: true });
  }
  const checkVerifyImage = () => {
    if (!ctx.verifyImage || !ctx.imagePresent) return null;
    const vr = preflightContainer(ctx.verifyImage, ctx.imagePresent, checks);
    if (!vr.ok) {
      return { ok: false, placement, error: `preflight: verify image "${ctx.verifyImage}" is not present locally and this dispatch requires trusted verification`, checks: vr.checks };
    }
    return null;
  };
  switch (placement) {
    case 'host': {
      const resolve = ctx.resolveBin || hostBinaryResolver(env);
      const r = preflightHost(engine, spec, resolve, checks, ctx);
      if (!r.ok) {
        return { ok: false, placement, error: `preflight: engine "${engine}" needs "${spec.command}" on PATH but it could not be resolved`, checks: r.checks };
      }
      const vErr = checkVerifyImage();
      if (vErr) return vErr;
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
      if (ctx.verifyImage && ctx.verifyImage !== image) {
        const vErr = checkVerifyImage();
        if (vErr) return vErr;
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

const memoizedPathResolverCache = new Map();

export async function probeRepoToolRequirements({
  workspaceDir,
  fileExists,
  env = process.env,
  resolveBin,
  concurrency = 4,
  platform = process.platform,
} = {}) {
  const existsFn = fileExists || ((rel) => Boolean(workspaceDir) && existsSync(join(workspaceDir, rel)));
  const reqs = inferRepoToolRequirements(existsFn, platform);
  if (reqs.length === 0) return { requirements: [], missing: [] };

  const baseResolve = resolveBin || hostBinaryResolver(env);
  const probeOne = async (req) => {
    const useSharedCache = !resolveBin;
    const cacheKey = `${req.command}:${env.PATH || env.Path || ''}`;
    let fn = useSharedCache ? memoizedPathResolverCache.get(cacheKey) : null;
    if (!fn) {
      fn = memoizeSuccessful(async () => {
        const path = baseResolve(req.command);
        if (!path) throw new Error(`missing:${req.command}`);
        return path;
      });
      if (useSharedCache) memoizedPathResolverCache.set(cacheKey, fn);
    }
    try {
      const resolved = await fn();
      return { ...req, ok: true, resolved };
    } catch {
      return { ...req, ok: false, resolved: null };
    }
  };

  const results = await mapWithConcurrency(reqs, concurrency, probeOne);
  return {
    requirements: results,
    missing: results.filter((r) => !r.ok).map((r) => r.command),
  };
}
