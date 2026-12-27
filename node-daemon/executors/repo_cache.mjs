// node-daemon/executors/repo_cache.mjs — F17-Δ32 Pre-warmed local repo mirror
// and dependency cache helpers.
//
// Maintains a bare mirror under <cacheDir>/<owner>/<name>.git using SAFE_GIT
// (hooks/fsmonitor disabled). Work item checkouts clone from the mirror with
// --no-hardlinks so each work item remains 100% filesystem-isolated and can
// never mutate shared git hooks or object stores.

import { execFile } from 'node:child_process';
import { existsSync } from 'node:fs';
import { mkdir, stat } from 'node:fs/promises';
import { join, resolve } from 'node:path';
import { promisify } from 'node:util';

const execFileAsync = promisify(execFile);
const SAFE_GIT = ['-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false'];
const SEG_RE = /^(?!\.{1,2}$)[A-Za-z0-9._-]{1,100}$/;

const exists = (p) => stat(p).then(() => true, () => false);

/**
 * Ensure a local bare mirror exists and is updated from `sourcePath`.
 * Returns the mirror path when successful, or '' on invalid input.
 * @param {{cacheDir: string, owner: string, name: string, sourcePath: string, runGit?: (args: string[]) => Promise<string>}} opts
 */
export async function ensureRepoMirror({ cacheDir, owner, name, sourcePath, runGit }) {
  if (!cacheDir || !sourcePath || !SEG_RE.test(owner || '') || !SEG_RE.test(name || '')) {
    return '';
  }
  const git = runGit || (async (args) => (await execFileAsync('git', [...SAFE_GIT, ...args], { timeout: 300_000 })).stdout.trim());
  const root = resolve(cacheDir);
  const mirrorDir = join(root, owner, `${name}.git`);
  await mkdir(join(root, owner), { recursive: true, mode: 0o700 });
  if (await exists(join(mirrorDir, 'HEAD'))) {
    await git(['-C', mirrorDir, 'fetch', '--quiet', '--prune', sourcePath, '+refs/heads/*:refs/heads/*', '+refs/tags/*:refs/tags/*']);
    return mirrorDir;
  }
  await git(['clone', '--quiet', '--bare', '--', sourcePath, mirrorDir]);
  return mirrorDir;
}

/**
 * Resolve optional pre-warmed dependency cache mounts (read-only) for containers
 * when AEGIS_REPO_CACHE_DIR contains shared language caches (npm/go/pip).
 * @param {{cacheDir?: string}} [opts]
 * @returns {string[]}
 */
export function resolveDependencyCacheMounts({ cacheDir = process.env.AEGIS_REPO_CACHE_DIR } = {}) {
  const raw = String(cacheDir || '').trim();
  if (!raw) return [];
  const base = resolve(raw, 'deps');
  const candidates = [
    { host: join(base, 'npm'), container: '/cache/npm' },
    { host: join(base, 'gomod'), container: '/cache/gomod' },
    { host: join(base, 'pip'), container: '/cache/pip' },
  ];
  const mounts = [];
  for (const c of candidates) {
    if (existsSync(c.host)) {
      mounts.push(`${c.host}:${c.container}:ro`);
    }
  }
  return mounts;
}
