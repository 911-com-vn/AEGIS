// node-daemon/executors/workitem_workspace.mjs - one checkout per work item (F16).
//
// Runs of one work item share a clone, so a later stage sees what an earlier
// one changed; other work items cannot touch it. A clone rather than a
// `git worktree`: a worktree's .git points back into the source repository,
// which is not mounted in the agent container, and mounting it would let the
// agent edit that repository's hooks.
//
// The agent owns the clone once it exists. The host never runs git inside it
// again: the agent can write its config and hooks. What the harness needs from
// git happens in a bare repository beside the clone (trusted_repo.mjs), which
// also remembers the commit that the work started from.

import { execFile } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { chmod, constants, cp, lstat, mkdir, mkdtemp, readdir, readFile, rename, rm, stat, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { basename, dirname, join, resolve } from 'node:path';
import { promisify } from 'node:util';
import { readCheckpoint, restoreCheckpoint } from '../checkpoint.mjs';
import { ensureRepoMirror } from './repo_cache.mjs';
import { setBase, trustedGit } from './trusted_repo.mjs';

const run = promisify(execFile);
const WORK_ITEM = /^wi_[A-Za-z0-9]{1,64}$/;
const BRANCH_SLOT = /^attempt-[1-9]$/;
const STAGE_RUN = /^stgr_[A-Za-z0-9]{1,64}$/;
const NAME = /^(?!\.{1,2}$)[A-Za-z0-9._-]{1,100}$/;
const COMMIT = /^[0-9a-f]{7,40}$/;
// Git for Windows turns line endings into CRLF by default. The agent works on
// Linux, and the harness would see a change in every file.
const SAFE_GIT = ['-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false', '-c', 'core.autocrlf=false', '-c', 'core.eol=lf', '-c', 'core.longpaths=true'];

// Files of ours in a harness repository: the winners that were promoted, and
// what the checkout of an attempt was made from.
const PROMOTED = 'aegis-promoted';
const SLOT_START = 'aegis-slot-start';
// Beside the checkouts of an item: how often the item had moved to another node
// when they were made.
const GENERATION = 'aegis-generation';

const git = async (args, { timeout = 300_000 } = {}) => (await run('git', [...SAFE_GIT, ...args], {
  timeout, env: { ...process.env, GIT_TERMINAL_PROMPT: '0' },
})).stdout.trim();

const exists = (p) => stat(p).then(() => true, () => false);

/** `src:dst[:mode]`, where src may start with a Windows drive letter. */
export function parseMount(spec) {
  const m = /^((?:[A-Za-z]:)?[^:]*):([^:]+)(?::([^:]+))?$/.exec(String(spec || ''));
  return m ? { src: m[1], dst: m[2], mode: m[3] || '' } : null;
}

/** Where the clones of all work items live. */
export function workItemsDir({ mount, baseDir }) {
  const root = resolve(parseMount(mount)?.src ?? '');
  return resolve(baseDir || join(dirname(root), `.aegis-workitems-${basename(root)}`));
}

async function originURL(repo) {
  return git(['-C', repo, 'remote', 'get-url', 'origin']).catch(() => '');
}

/** The URL without any user or token it carries. */
export function withoutCredentials(url) {
  return String(url).replace(/^([a-z+]+:\/\/)[^/@]*@/i, '$1');
}

async function findSource(root, owner, name) {
  const want = `${owner}/${name}`.toLowerCase();
  const isWanted = (url) => {
    const u = url.replace(/\/+$/, '').replace(/\.git$/, '').toLowerCase();
    return u.endsWith(`/${want}`) || u.endsWith(`:${want}`);
  };
  const named = join(root, owner, name);
  if (await exists(join(named, '.git'))) return named;
  // The name alone can be the repository of another owner.
  const short = join(root, name);
  if (await exists(join(short, '.git'))) {
    const url = await originURL(short);
    if (!url || isWanted(url)) return short;
  }
  if (await exists(join(root, '.git')) && isWanted(await originURL(root))) return root;
  return '';
}

/**
 * A bare clone of a repository that nobody checked out on this node, kept
 * beside the clones of the work items. The node's own git login is used, so a
 * private repository needs `git clone` to work for the user of the daemon.
 */
async function fetchSource({ base, owner, name }) {
  const dir = join(`${base}-repos`, owner, `${name}.git`);
  if (await exists(join(dir, 'HEAD'))) return dir;
  const from = `${(process.env.AEGIS_GIT_BASE_URL || 'https://github.com').replace(/\/+$/, '')}/${owner}/${name}.git`;
  const tmp = `${dir}.partial-${randomBytes(6).toString('hex')}`;
  try {
    await mkdir(dirname(dir), { recursive: true, mode: 0o700 });
    await git(['clone', '--quiet', '--bare', '--', from, tmp], { timeout: 15 * 60_000 });
    await rename(tmp, dir);
  } catch (err) {
    await rm(tmp, { recursive: true, force: true }).catch(() => {});
    if (!(await exists(join(dir, 'HEAD')))) {
      throw new Error(`${withoutCredentials(from)} cannot be cloned: ${withoutCredentials(err?.stderr?.trim() || err.message)}`);
    }
  }
  return dir;
}

/**
 * Create the harness repository and choose the commit to start from: the wanted
 * one, or the newest of the default branch at the origin. The node's own copy
 * may be old, and is used only when the origin does not answer.
 * @returns {Promise<string>} a note for the run, if there is something to tell
 */
async function createHarness({ repo, source, url, ref }) {
  await git(['clone', '--quiet', '--bare', '--no-hardlinks', '--', source, repo]);
  // It may carry a password; the fetch below names the address itself.
  await trustedGit(repo, ['remote', 'remove', 'origin']).catch(() => {});
  let start = ref || 'HEAD';
  let note = '';
  if (url) {
    // With the node's own git configuration: it may hold the login.
    const fetch = (what) => git([`--git-dir=${repo}`, 'fetch', '--quiet', '--no-tags', '--', url, what], { timeout: 120_000 });
    try {
      await fetch('+HEAD:refs/aegis/upstream');
      if (!ref) start = 'refs/aegis/upstream';
      else await trustedGit(repo, ['cat-file', '-e', `${ref}^{commit}`]).catch(() => fetch(ref));
    } catch {
      note = `could not reach the origin of the repository: starting from the node's copy, which may be old`;
    }
  }
  await setBase(repo, (await trustedGit(repo, ['rev-parse', '--verify', `${start}^{commit}`])).trim());
  return note;
}

/**
 * A harness repository for a directory that is not a clone of ours. Create it
 * before the agent starts.
 */
export async function temporaryHarness(dir) {
  if (!(await exists(join(dir, '.git')))) throw new Error(`not a git repository: ${dir}`);
  const tmp = await mkdtemp(join(tmpdir(), 'aegis-harness-'));
  const dispose = () => rm(tmp, { recursive: true, force: true }).catch(() => {});
  try {
    const repo = join(tmp, 'repo.git');
    await git(['clone', '--quiet', '--bare', '--no-hardlinks', '--', dir, repo]);
    await setBase(repo, (await trustedGit(repo, ['rev-parse', '--verify', 'HEAD^{commit}'])).trim());
    return { repo, dispose };
  } catch (err) {
    await dispose();
    throw err;
  }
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
 * @param {{mount: string, spec?: {work_item_id?: string, repository?: string, ref?: string, branch_slot?: string,
 *   slot_start?: string, promote?: {slot: string, id: string, optional?: boolean}}, baseDir?: string, cacheDir?: string,
 *   placement?: {generation?: number, missing?: string, checkpoint?: {sha256: string, base_sha: string, commit_sha: string,
 *   tree_sha: string, stage_run_id: string}}, fetchCheckpoint?: (sha256: string) => Promise<Buffer>}} opts
 * @returns {Promise<{dir: string, mount: string, harness: string, note?: string} | {error: string} | null>}
 *   null when the dispatch names no repository.
 *
 * An attempt of a bestOf stage (branch_slot) has a checkout of its own. It
 * starts as a copy of the main one, and is made anew when slot_start changes.
 *
 * placement says how often the item has moved. After a move the checkouts of
 * this node are out of date: they are dropped, and the main one is made from the
 * checkpoint, as it is when it is not here at all.
 */
export async function prepareWorkspace({ mount, spec, baseDir, cacheDir, placement, fetchCheckpoint }) {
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
    return { error: 'workspace_read_only: a factory needs a node whose workspace mount can be written' };
  }
  const root = resolve(parsed.src);
  const base = workItemsDir({ mount, baseDir });
  const dir = slot
    ? join(base, spec.work_item_id, slot, name)
    : join(base, spec.work_item_id, name);
  const harness = `${dir}.harness.git`;
  const done = { dir, harness, mount: `${dir}:${parsed.dst}${parsed.mode ? `:${parsed.mode}` : ''}` };
  const itemDir = join(base, spec.work_item_id);
  const main = join(itemDir, name);
  const checkpoint = placement?.checkpoint;
  let failed = 'workspace_prepare_failed';
  try {
    await alone(itemDir, async () => {
      const generation = Number(placement?.generation) || 0;
      if (generation > 0) {
        const here = await generationOf(itemDir);
        failed = 'workspace_moved';
        if (generation < here) throw new Error('the work item has moved to another node since');
        if (generation > here) {
          await dropCheckouts(itemDir);
          await mkdir(itemDir, { recursive: true, mode: 0o700 });
          await writeFile(join(itemDir, GENERATION), String(generation));
        }
      }
      let missing = null; // the winner to promote ran on the node that was lost
      if (spec.promote) {
        failed = 'workspace_promote_failed';
        await promoteBranchSlot({ baseDir: base, workItemId: spec.work_item_id, repoName: name, winnerSlot: spec.promote.slot, id: spec.promote.id })
          .catch((err) => { if (err.code !== 'WINNER_MISSING') throw err; missing = err; });
        if (missing && checkpoint?.stage_run_id === spec.promote.id) await dropCheckouts(itemDir);
      }
      if (!(await exists(main))) {
        if (checkpoint) {
          failed = 'workspace_restore_failed';
          const c = readCheckpoint(await fetchCheckpoint(checkpoint.sha256), checkpoint);
          const promoted = [...new Set([...c.promoted, checkpoint.stage_run_id])];
          const note = await makeCheckout({ dir: main, base, root, owner, name, cacheDir, spec: { ...spec, ref: c.base }, fill: async (tmp, tmpHarness) => {
            await restoreCheckpoint({ repo: tmpHarness, dir: tmp, checkpoint: c });
            await writeFile(join(tmpHarness, PROMOTED), promoted.join('\n'));
          } });
          done.note = `the work so far was restored from the checkpoint of ${checkpoint.stage_run_id}${note ? `; ${note}` : ''}`;
          if (promoted.includes(spec.promote?.id)) missing = null;
        } else if (placement?.missing) {
          failed = 'workspace_restore_failed';
          throw new Error(placement.missing);
        }
      }
      if (missing && !spec.promote.optional) throw missing;
      if (slot && spec.slot_start && await exists(harness) && await readText(join(harness, SLOT_START)) !== spec.slot_start) {
        await discard(dirname(dir));
      }
    });
  } catch (err) {
    return { error: `${failed}: ${err.message}` };
  }
  if (await exists(dir)) return done;
  try {
    const note = await makeCheckout({ dir, copyOf: slot && await exists(main) ? main : '', base, root, owner, name, cacheDir, spec,
      fill: slot && spec.slot_start ? (_tmp, tmpHarness) => writeFile(join(tmpHarness, SLOT_START), String(spec.slot_start)) : null });
    if (note) done.note = note;
    return done;
  } catch (err) {
    return { error: err.message };
  }
}

/**
 * Make a checkout and its harness repository, from the repository or as a copy
 * of another one.
 * @returns {Promise<string>} a note for the run, or ''
 */
async function makeCheckout({ dir, copyOf = '', base, root, owner, name, cacheDir, spec, fill }) {
  const harness = `${dir}.harness.git`;
  let note = '';
  // Never the shared directory instead: it may hold the repository of another
  // factory, or the work of a person.
  let source;
  try {
    source = await findSource(root, owner, name) || await fetchSource({ base, owner, name });
  } catch (err) {
    throw new Error(`workspace_repository_missing: ${err.message}`);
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
  const suffix = `.partial-${randomBytes(6).toString('hex')}`;
  const tmp = dir + suffix;
  const tmpHarness = harness + suffix;
  try {
    if (spec.ref && !COMMIT.test(spec.ref)) throw new Error(`not a commit id: ${spec.ref}`);
    await mkdir(dirname(dir), { recursive: true, mode: 0o700 });
    await chmod(base, 0o700);
    if (copyOf) {
      await copyTree(`${copyOf}.harness.git`, tmpHarness);
      await copyTree(copyOf, tmp);
    } else {
      const url = await originURL(source);
      note = await createHarness({ repo: tmpHarness, source: cloneSource, url, ref: spec.ref });
      await trustedGit(tmpHarness, ['update-ref', 'refs/heads/aegis-start', 'refs/aegis/base']);
      // For a benchmark the clone holds nothing newer than the start: later
      // commits have the solution. A plain local clone copies every object.
      const history = spec.without_later_commits ? ['--no-local', '--single-branch', '--no-tags'] : ['--no-hardlinks'];
      await git(['clone', '--quiet', ...history, '--branch', 'aegis-start', '--', tmpHarness, tmp]);
      await git(['-C', tmp, 'checkout', '--quiet', '--detach']);
      await git(['-C', tmp, 'branch', '--quiet', '-D', 'aegis-start']);
      const shown = withoutCredentials(url);
      if (shown) await git(['-C', tmp, 'remote', 'set-url', 'origin', shown]);
    }
    await fill?.(tmp, tmpHarness);
    await openToAgent(tmp);
    // The clone last: whoever sees it finds its harness repository too.
    await rename(tmpHarness, harness).catch(async (err) => { if (!(await exists(harness))) throw err; });
    await rename(tmp, dir);
  } catch (err) {
    for (const p of [tmp, tmpHarness]) await rm(p, { recursive: true, force: true }).catch(() => {});
    if (await exists(dir)) return note;
    throw new Error(`workspace_prepare_failed: ${spec.repository}: ${err?.stderr?.trim() || err.message}`);
  }
  return note;
}

const readText = (path) => readFile(path, 'utf8').catch(() => '');

// One change at a time to the set of checkouts of a work item.
const busy = new Map();
async function alone(key, fn) {
  const turn = (busy.get(key) ?? Promise.resolve()).then(fn);
  const settled = turn.catch(() => {});
  busy.set(key, settled);
  try {
    return await turn;
  } finally {
    if (busy.get(key) === settled) busy.delete(key);
  }
}

const generationOf = async (itemDir) => Number(await readText(join(itemDir, GENERATION))) || 1;

async function dropCheckouts(itemDir) {
  for (const name of await readdir(itemDir).catch(() => [])) {
    if (name !== GENERATION && !name.startsWith('.old-')) await discard(join(itemDir, name));
  }
}

/**
 * Drop what this node holds of a work item that has moved away. A checkout made
 * after the move (the item came back) stays.
 */
export async function dropWorkItem({ baseDir, workItemId, generation }) {
  if (!WORK_ITEM.test(workItemId || '') || !(generation > 1)) throw new Error('dropWorkItem: invalid work item or generation');
  const itemDir = join(resolve(baseDir), workItemId);
  await alone(itemDir, async () => {
    if (await generationOf(itemDir) < generation) await rm(itemDir, { recursive: true, force: true }).catch(() => dropCheckouts(itemDir));
  });
}

/**
 * Take a checkout away in one step. Files that only the container's user may
 * delete stay behind under a name that nothing reads.
 */
async function discard(path) {
  const old = join(dirname(path), `.old-${randomBytes(6).toString('hex')}`);
  try {
    await rename(path, old);
  } catch (err) {
    if (err.code === 'ENOENT') return;
    throw err;
  }
  await rm(old, { recursive: true, force: true }).catch(() => {});
}

/** Copy a checkout as it is. Links are copied as links and never followed. */
async function copyTree(from, to) {
  await cp(from, to, {
    recursive: true, verbatimSymlinks: true, preserveTimestamps: true, mode: constants.COPYFILE_FICLONE,
    filter: async (path) => {
      const info = await lstat(path);
      return info.isFile() || info.isDirectory() || info.isSymbolicLink();
    },
  });
}

/**
 * Make the checkout of a winning Best-of-N attempt, with its harness
 * repository, the main one of the work item, and drop all attempts (F16-Δ15).
 *
 * Every later run asks for this, so a promotion that was done is remembered in
 * the harness repository, and one that was interrupted is finished.
 * @param {{baseDir: string, workItemId: string, repoName: string, winnerSlot: string, id: string}} opts
 *   id: the stage run that won.
 */
export async function promoteBranchSlot({ baseDir, workItemId, repoName, winnerSlot, id }) {
  if (!WORK_ITEM.test(workItemId || '') || !NAME.test(repoName || '') || !BRANCH_SLOT.test(winnerSlot || '') || !STAGE_RUN.test(id || '')) {
    throw new Error('promoteBranchSlot: invalid workItemId, repoName, winnerSlot or id');
  }
  const wiDir = join(resolve(baseDir), workItemId);
  const main = join(wiDir, repoName);
  const winner = join(wiDir, winnerSlot, repoName);
  const harness = (dir) => `${dir}.harness.git`;
  const promoted = async (dir) => (await readText(join(harness(dir), PROMOTED))).split('\n').filter(Boolean);
  const missing = () => Object.assign(new Error(`the checkout of the winner ${winnerSlot} is not on this node`), { code: 'WINNER_MISSING' });

  let done = await promoted(main);
  if (!done.includes(id)) {
    if (!(await exists(winner)) || !(await exists(harness(winner)))) throw missing();
    // The winner's own list has what an interrupted promotion took from main.
    done = [...new Set([...await promoted(winner), ...done])].filter((x) => x !== id).concat(id);
    await writeFile(join(harness(winner), PROMOTED), done.join('\n'));
    // The checkout goes first and comes back last: whoever sees it finds the
    // harness repository that belongs to it.
    await discard(main);
    await discard(harness(main));
    await rename(harness(winner), harness(main));
  }
  if (!(await exists(main))) {
    if (done.at(-1) !== id || !(await exists(winner))) throw missing();
    await rename(winner, main);
    for (const name of await readdir(wiDir)) if (BRANCH_SLOT.test(name)) await discard(join(wiDir, name));
  }
  return { dir: main };
}
