// node-daemon/executors/workitem_workspace.mjs - one checkout per work item (F16).
//
// Runs of one work item share a clone, so a later stage sees what an earlier
// one changed; other work items cannot touch it. A clone rather than a
// `git worktree`: a worktree's .git points back into the source repository,
// which is not mounted in the agent container, and mounting it would let the
// agent edit that repository's hooks.
//
// The agent owns the clone once it exists. The host never runs git inside it
// again: the agent can write its config and hooks.

import { execFile } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { chmod, lstat, mkdir, readdir, rename, rm, stat } from 'node:fs/promises';
import { basename, dirname, join, resolve } from 'node:path';
import { promisify } from 'node:util';
import { ensureRepoMirror } from './repo_cache.mjs';

const run = promisify(execFile);
const WORK_ITEM = /^wi_[A-Za-z0-9]{1,64}$/;
const BRANCH_SLOT = /^attempt-[1-9]$/;
const NAME = /^(?!\.{1,2}$)[A-Za-z0-9._-]{1,100}$/;
const COMMIT = /^[0-9a-f]{7,40}$/;
const SAFE_GIT = ['-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false'];

const git = async (args) => (await run('git', [...SAFE_GIT, ...args], { timeout: 300_000 })).stdout.trim();

const exists = (p) => stat(p).then(() => true, () => false);

/** `src:dst[:mode]`, where src may start with a Windows drive letter. */
export function parseMount(spec) {
  const m = /^((?:[A-Za-z]:)?[^:]*):([^:]+)(?::([^:]+))?$/.exec(String(spec || ''));
  return m ? { src: m[1], dst: m[2], mode: m[3] || '' } : null;
}

async function originURL(repo) {
  return git(['-C', repo, 'remote', 'get-url', 'origin']).catch(() => '');
}

/** The URL without any user or token it carries. */
export function withoutCredentials(url) {
  return String(url).replace(/^([a-z+]+:\/\/)[^/@]*@/i, '$1');
}

async function findSource(root, owner, name) {
  for (const dir of [join(root, owner, name), join(root, name)]) {
    if (await exists(join(dir, '.git'))) return dir;
  }
  if (await exists(join(root, '.git'))) {
    const url = (await originURL(root)).replace(/\.git$/, '').toLowerCase();
    const want = `${owner}/${name}`.toLowerCase();
    if (url.endsWith(`/${want}`) || url.endsWith(`:${want}`)) return root;
  }
  return '';
}

// The agent container runs as its own user. Other host users are kept out by
// the 0700 directory that holds every clone.
async function openToAgent(path) {
  const info = await lstat(path);
  if (info.isSymbolicLink()) return;
  if (info.isDirectory()) {
    await chmod(path, 0o777);
    for (const entry of await readdir(path)) await openToAgent(join(path, entry));
    return;
  }
  await chmod(path, info.mode & 0o111 ? 0o777 : 0o666);
}

/**
 * @param {{mount: string, spec?: {work_item_id?: string, repository?: string, ref?: string, branch_slot?: string}, baseDir?: string, cacheDir?: string}} opts
 * @returns {Promise<{dir: string, mount: string, note?: string} | {error: string} | {note: string} | null>}
 *   null when the dispatch names no repository; a bare note when the run has to
 *   use the shared mount.
 */
export async function prepareWorkspace({ mount, spec, baseDir, cacheDir }) {
  if (!spec || !spec.repository) return null;
  const [owner, name, ...rest] = String(spec.repository).split('/');
  if (rest.length || !NAME.test(owner || '') || !NAME.test(name || '') || !WORK_ITEM.test(spec.work_item_id || '')) {
    return { error: `workspace_invalid: ${spec.work_item_id} ${spec.repository}` };
  }
  const slot = spec.branch_slot ? String(spec.branch_slot).trim() : '';
  if (slot && !BRANCH_SLOT.test(slot)) {
    return { error: `workspace_invalid_branch_slot: ${slot}` };
  }
  const parsed = parseMount(mount);
  if (!parsed || parsed.mode.split(',').includes('ro')) {
    return { note: 'shared workspace: the node mount is read only or unreadable' };
  }
  const root = resolve(parsed.src);
  const base = resolve(baseDir || join(dirname(root), `.aegis-workitems-${basename(root)}`));
  const dir = slot
    ? join(base, spec.work_item_id, slot, name)
    : join(base, spec.work_item_id, name);
  const done = { dir, mount: `${dir}:${parsed.dst}${parsed.mode ? `:${parsed.mode}` : ''}` };
  if (await exists(dir)) return done;

  const source = await findSource(root, owner, name);
  if (!source) {
    return { note: `shared workspace: ${spec.repository} is not checked out under ${root}` };
  }
  let cloneSource = source;
  const effectiveCacheDir = cacheDir ?? process.env.AEGIS_REPO_CACHE_DIR ?? '';
  if (effectiveCacheDir) {
    try {
      const mirror = await ensureRepoMirror({ cacheDir: effectiveCacheDir, owner, name, sourcePath: source });
      if (mirror) cloneSource = mirror;
    } catch {
      // Fail open to direct source clone when local mirror refresh fails.
    }
  }
  // Two runs of one work item may prepare at once: each clones apart and the
  // first rename wins.
  const tmp = `${dir}.partial-${randomBytes(6).toString('hex')}`;
  try {
    await mkdir(dirname(dir), { recursive: true, mode: 0o700 });
    await chmod(base, 0o700);
    await git(['clone', '--quiet', '--no-hardlinks', '--', cloneSource, tmp]);
    const origin = withoutCredentials(await originURL(source));
    if (origin) await git(['-C', tmp, 'remote', 'set-url', 'origin', origin]);
    if (spec.ref) {
      if (!COMMIT.test(spec.ref)) throw new Error(`not a commit id: ${spec.ref}`);
      await git(['-C', tmp, 'checkout', '--quiet', '--detach', spec.ref]);
    }
    await openToAgent(tmp);
    await rename(tmp, dir);
  } catch (err) {
    await rm(tmp, { recursive: true, force: true }).catch(() => {});
    if (await exists(dir)) return done;
    return { error: `workspace_prepare_failed: ${spec.repository}: ${err?.stderr?.trim() || err.message}` };
  }
  return done;
}

/**
 * Promote the winning Best-of-N branch slot to the canonical work item checkout
 * and delete all losing branch slot directories (F16-Δ15).
 * @param {{baseDir: string, workItemId: string, repoName: string, winnerSlot: string, loserSlots?: string[]}} opts
 */
export async function promoteBranchSlot({ baseDir, workItemId, repoName, winnerSlot, loserSlots = [] }) {
  if (!WORK_ITEM.test(workItemId || '') || !NAME.test(repoName || '') || !BRANCH_SLOT.test(winnerSlot || '')) {
    throw new Error('promoteBranchSlot: invalid workItemId, repoName, or winnerSlot');
  }
  const base = resolve(baseDir);
  const wiDir = join(base, workItemId);
  const winnerDir = join(wiDir, winnerSlot, repoName);
  const canonicalDir = join(wiDir, repoName);
  if (!(await exists(winnerDir))) {
    throw new Error(`promoteBranchSlot: winner checkout missing at ${winnerDir}`);
  }
  await rm(canonicalDir, { recursive: true, force: true });
  await rename(winnerDir, canonicalDir);
  await rm(join(wiDir, winnerSlot), { recursive: true, force: true }).catch(() => {});
  for (const loser of loserSlots) {
    if (BRANCH_SLOT.test(loser || '')) {
      await rm(join(wiDir, loser), { recursive: true, force: true }).catch(() => {});
    }
  }
  return { dir: canonicalDir };
}
