// node-daemon/change_export.mjs - hand a verified change to the gateway.
//
// The gateway opens the pull request, so that no node and no agent holds a
// GitHub token. It asks for the commit that passed verification; only that one
// is given out, from the harness repository, which the agent cannot reach. With
// `checkpoint` it asks for the state after a stage instead (checkpoint.mjs).

import { createHash } from 'node:crypto';
import { readdir, stat } from 'node:fs/promises';
import { join } from 'node:path';
import { gzipSync } from 'node:zlib';
import { holdsCheckpoint, packCheckpoint, readFiles } from './checkpoint.mjs';
import { trustedGit } from './executors/trusted_repo.mjs';

const CHUNK = 512 * 1024; // NATS messages are limited to 1 MiB
const ID = { work_item_id: /^wi_[A-Za-z0-9]{1,64}$/, repository: /^[A-Za-z0-9._-]{1,100}\/(?!\.{1,2}$)[A-Za-z0-9._-]{1,100}$/, commit: /^[0-9a-f]{40}$/ };

export const changeSubject = (nodeId) => `aegis.v1.node.${nodeId}.change`;

const verifiedIn = async (repo) => (await trustedGit(repo, ['rev-parse', '--verify', 'refs/aegis/verified'])).trim();

/**
 * The harness repository of a work item that has a commit. When a
 * bestOf stage was the last one, that is still the one of the winning attempt.
 */
async function holding(dir, name, has) {
  const slots = (await readdir(dir).catch(() => [])).filter((n) => /^attempt-[1-9]$/.test(n)).sort();
  const repos = [];
  for (const repo of ['', ...slots].map((slot) => join(dir, slot, name))) if (await stat(repo).catch(() => null)) repos.push(repo);
  if (!repos.length) throw new Error('this node does not hold the work item');
  for (const repo of repos) if (await has(repo)) return repo;
  return repos[0];
}

/** Read a verified commit as a list of files. */
export async function readChange(repo, commit) {
  if (await verifiedIn(repo) !== commit) throw new Error('this commit is not the one that passed verification');
  return readFiles(repo, commit);
}

/**
 * Answer the gateway's requests, one part at a time.
 * @param {{baseDir: () => string, ttlMs?: number}} opts
 */
export function createChangeExport({ baseDir, ttlMs = 5 * 60_000 }) {
  const packed = new Map(); // the parts of one change come right after another
  return async (request) => {
    try {
      for (const [k, re] of Object.entries(ID)) if (!re.test(request?.[k] ?? '')) throw new Error(`invalid ${k}`);
      const { work_item_id: id, repository, commit } = request;
      const checkpoint = request.checkpoint === true;
      const key = `${checkpoint}:${id}:${commit}`;
      let entry = packed.get(key);
      if (!entry) {
        const has = checkpoint ? (repo) => holdsCheckpoint(repo, commit) : async (repo) => await verifiedIn(repo).catch(() => '') === commit;
        const repo = await holding(join(baseDir(), id), `${repository.split('/')[1]}.harness.git`, has);
        const data = checkpoint ? await packCheckpoint(repo, commit) : gzipSync(JSON.stringify(await readChange(repo, commit)));
        entry = { data, sha256: createHash('sha256').update(data).digest('hex') };
        packed.set(key, entry);
        setTimeout(() => packed.delete(key), ttlMs).unref();
      }
      const offset = Math.max(0, Math.trunc(Number(request.offset) || 0));
      return { size: entry.data.length, sha256: entry.sha256, data: entry.data.subarray(offset, offset + CHUNK).toString('base64') };
    } catch (err) {
      return { error: String(err?.message ?? err).slice(0, 500) };
    }
  };
}
