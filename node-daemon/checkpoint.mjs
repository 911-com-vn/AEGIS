// node-daemon/checkpoint.mjs - the work of an item as an archive, so that
// another node can go on when this one is lost (AG-13).
//
// An archive is the commit that the harness repository made of the checkout, as
// a list of files that differ from the base, in the format of a change export.
// It is not a copy of the directory: what git ignores (node_modules, build
// output, .env), the agent's own commits and stashes, and its git configuration
// are left out. The setup commands run again on the other node.
//
// Whoever restores an archive did not make it. Everything in it is checked, and
// only git writes files, in a repository of the harness.

import { createHash, randomBytes } from 'node:crypto';
import { readFile, rm } from 'node:fs/promises';
import { join } from 'node:path';
import { gunzipSync, gzipSync } from 'node:zlib';
import { getBase, trustedGit } from './executors/trusted_repo.mjs';

export const MAX_FILES = 200;
export const MAX_BYTES = 5 * 1024 * 1024;
export const MAX_PACKED = 8 * 1024 * 1024;
const MAX_UNPACKED = 16 * 1024 * 1024; // base64 and names included
const LAST = 'refs/aegis/checkpoint';
const PROMOTED = 'aegis-promoted';
const SHA1 = /^[0-9a-f]{40}$/;
const STAGE_RUN = /^stgr_[A-Za-z0-9]{1,64}$/;

const line = (s) => s.trim();
const treeOf = async (repo, commit) => line(await trustedGit(repo, ['rev-parse', '--verify', `${commit}^{tree}`]));
const refOf = (commit) => `refs/aegis/checkpoints/${commit}`;

/** The files of a commit that differ from the base. */
export async function readFiles(repo, commit) {
  const base = await getBase(repo);
  const raw = (await trustedGit(repo, ['diff-tree', '-r', '-z', '--raw', '--no-abbrev', base, commit])).split('\0').filter(Boolean);
  const files = [];
  let size = 0;
  if (raw.length / 2 > MAX_FILES) throw new Error(`too many files: ${raw.length / 2}`);
  for (let i = 0; i + 1 < raw.length; i += 2) {
    const [, mode, , sha, status] = raw[i].split(' ');
    const path = raw[i + 1];
    if (status === 'D') {
      files.push({ path, deleted: true });
      continue;
    }
    size += mode === '160000' ? 0 : Number(await trustedGit(repo, ['cat-file', '-s', sha]));
    if (size > MAX_BYTES) throw new Error(`the change is larger than ${MAX_BYTES} bytes`);
    const content = mode === '160000' ? '' : (await trustedGit(repo, ['cat-file', 'blob', sha], { encoding: 'buffer' })).toString('base64');
    files.push({ path, mode, sha, added: status === 'A', content });
  }
  return { base, commit, tree: await treeOf(repo, commit), files };
}

/**
 * Keep the state of a checkout after a run, for packCheckpoint.
 * @param {{repo: string, commit?: string, snapshot: () => Promise<{commit: string, tree: string}>,
 *   scrub: (text: string) => string}} opts commit: the one that verification made, if it ran.
 * @returns {Promise<{base_sha: string, commit_sha: string, tree_sha: string}>}
 */
export async function keepCheckpoint({ repo, commit, snapshot, scrub }) {
  if (!commit) {
    const snap = await snapshot();
    // The same files get the same archive.
    const last = line(await trustedGit(repo, ['rev-parse', '--verify', '--quiet', LAST]).catch(() => ''));
    commit = last && await treeOf(repo, last) === snap.tree ? last : snap.commit;
  }
  const change = await readFiles(repo, commit);
  for (const f of change.files) {
    if (f.deleted) continue;
    if (!/^100(644|755)$/.test(f.mode)) throw new Error(`${f.path} is a link or a nested repository`);
    for (const text of [f.path, Buffer.from(f.content, 'base64').toString('utf8')]) {
      if (scrub(text) !== text) throw new Error('a changed file contains a credential of this node');
    }
  }
  // A ref of its own: the gateway may ask only after the next stage has ended.
  await trustedGit(repo, ['update-ref', refOf(commit), commit]);
  await trustedGit(repo, ['update-ref', LAST, commit]);
  return { base_sha: change.base, commit_sha: commit, tree_sha: change.tree };
}

export const holdsCheckpoint = (repo, commit) => trustedGit(repo, ['rev-parse', '--verify', '--quiet', refOf(commit)]).then(() => true, () => false);

export async function packCheckpoint(repo, commit) {
  if (!SHA1.test(commit) || !(await holdsCheckpoint(repo, commit))) throw new Error('there is no checkpoint of this commit');
  const promoted = (await readFile(join(repo, PROMOTED), 'utf8').catch(() => '')).split('\n').filter((id) => STAGE_RUN.test(id));
  return gzipSync(JSON.stringify({ ...await readFiles(repo, commit), object: await trustedGit(repo, ['cat-file', 'commit', commit]), promoted }));
}

function safePath(p) {
  if (typeof p !== 'string' || !p || p.length > 1024 || /[\\\0\n\r]/.test(p) || Buffer.from(p, 'utf8').toString('utf8') !== p) return false;
  return p.split('/').every((part) => part && part !== '.' && part !== '..' && part.toLowerCase() !== '.git');
}

const gitSha = (kind, content) => createHash('sha1').update(`${kind} ${content.length}\0`).update(content).digest('hex');

/**
 * Check an archive against what the gateway said it is. Throws on any doubt.
 * @param {Buffer} data
 * @param {{sha256: string, base_sha: string, commit_sha: string, tree_sha: string}} want
 */
export function readCheckpoint(data, want) {
  if (data.length > MAX_PACKED) throw new Error('the checkpoint is too large');
  if (createHash('sha256').update(data).digest('hex') !== want.sha256) throw new Error('the checkpoint does not match its hash');
  const c = JSON.parse(gunzipSync(data, { maxOutputLength: MAX_UNPACKED }).toString('utf8'));
  for (const k of ['base', 'commit', 'tree']) if (!SHA1.test(c[k]) || c[k] !== want[`${k}_sha`]) throw new Error('the checkpoint is of another commit');
  if (!Array.isArray(c.files) || c.files.length > MAX_FILES) throw new Error('the checkpoint has too many files');
  const seen = new Set();
  let size = 0;
  const files = c.files.map((f) => {
    if (!safePath(f?.path) || seen.has(f.path)) throw new Error(`the checkpoint has an invalid path: ${JSON.stringify(f?.path)}`.slice(0, 300));
    seen.add(f.path);
    if (f.deleted) return { path: f.path, deleted: true };
    if (f.mode !== '100644' && f.mode !== '100755') throw new Error(`${f.path} is not an ordinary file`);
    const content = Buffer.from(String(f.content ?? ''), 'base64');
    size += content.length;
    if (size > MAX_BYTES) throw new Error('the checkpoint is too large');
    const sha = gitSha('blob', content);
    if (sha !== f.sha) throw new Error(`${f.path} does not match its hash`);
    return { path: f.path, mode: f.mode, sha, content };
  });
  const object = Buffer.from(String(c.object ?? ''), 'utf8');
  if (object.length > 4096 || !object.toString('utf8').startsWith(`tree ${c.tree}\nparent ${c.base}\nauthor `) || gitSha('commit', object) !== c.commit) {
    throw new Error('the commit of the checkpoint is not what it says');
  }
  const promoted = Array.isArray(c.promoted) ? c.promoted.filter((id) => STAGE_RUN.test(id)) : [];
  return { base: c.base, commit: c.commit, tree: c.tree, files, object, promoted };
}

/**
 * Put a checked archive into a harness repository that starts from its base,
 * and its files into dir, a clean checkout of that base which is not yet
 * mounted for an agent.
 */
export async function restoreCheckpoint({ repo, dir, checkpoint: c }) {
  if (await getBase(repo) !== c.base) throw new Error(`the repository starts from another commit than ${c.base}`);
  const index = join(repo, `index-${randomBytes(6).toString('hex')}`);
  const env = { GIT_INDEX_FILE: index, GIT_WORK_TREE: dir };
  try {
    const entries = [];
    for (const f of c.files) {
      if (f.deleted) {
        entries.push(`0 ${'0'.repeat(40)}\t${f.path}\0`);
        continue;
      }
      await trustedGit(repo, ['hash-object', '-w', '--stdin'], { input: f.content });
      entries.push(`${f.mode} ${f.sha}\t${f.path}\0`);
    }
    await trustedGit(repo, ['read-tree', c.base], { env });
    // Deletions first: a directory may have become a file.
    entries.sort((a, b) => Number(b.startsWith('0 ')) - Number(a.startsWith('0 ')));
    await trustedGit(repo, ['update-index', '-z', '--index-info'], { env, input: entries.join('') });
    if (line(await trustedGit(repo, ['write-tree'], { env })) !== c.tree) throw new Error('the files of the checkpoint do not make its tree');
    // git leaves out a path that it does not accept, such as git~1, and goes on.
    const changed = (await trustedGit(repo, ['diff-tree', '-r', '-z', '--name-only', c.base, c.tree])).split('\0').filter(Boolean);
    if (changed.length !== c.files.length) throw new Error('the checkpoint has paths that git refuses');
    if (line(await trustedGit(repo, ['hash-object', '-t', 'commit', '-w', '--stdin'], { input: c.object })) !== c.commit) throw new Error('the commit of the checkpoint was not stored');
    await trustedGit(repo, ['read-tree', c.base], { env });
    await trustedGit(repo, ['read-tree', '--reset', '-u', c.commit], { env });
    await trustedGit(repo, ['update-ref', refOf(c.commit), c.commit]);
    await trustedGit(repo, ['update-ref', LAST, c.commit]);
  } finally {
    await rm(index, { force: true });
  }
}

export const checkpointSubject = (nodeId) => `aegis.v1.node.${nodeId}.checkpoint`;

/** Ask the gateway for an archive, one part at a time. */
export async function fetchCheckpoint({ nc, nodeId, workItemId, sha256, timeout = 30_000 }) {
  const parts = [];
  let size = 0;
  for (let total = 1; size < total;) {
    const msg = await nc.request(checkpointSubject(nodeId), JSON.stringify({ work_item_id: workItemId, sha256, offset: size }), { timeout });
    const part = msg.json();
    if (part.error) throw new Error(part.error);
    const data = Buffer.from(String(part.data ?? ''), 'base64');
    total = Number(part.size);
    if (!data.length || !(total > 0) || total > MAX_PACKED) throw new Error('the gateway sent an invalid checkpoint');
    parts.push(data);
    size += data.length;
  }
  return Buffer.concat(parts);
}
