// node-daemon/executors/trusted_repo.mjs - git on the work of an agent.
//
// An agent owns its checkout, .git included, so git run there on the node would
// obey the agent's configuration: a filter driver alone runs any command. The
// harness therefore keeps its own bare repository next to the checkout, outside
// the directory that is mounted for the agent, and reads the checkout only as a
// plain work tree.

import { execFile } from 'node:child_process';
import { randomBytes } from 'node:crypto';
import { rm } from 'node:fs/promises';
import { join } from 'node:path';

const BASE_REF = 'refs/aegis/base';
const HARNESS = { NAME: 'AEGIS', EMAIL: 'aegis@users.noreply.invalid' };

function trustedEnv(extra = {}) {
  const env = {};
  for (const k of ['PATH', 'LANG', 'TMPDIR', 'SYSTEMROOT', 'COMSPEC', 'PATHEXT']) {
    if (process.env[k] !== undefined) env[k] = process.env[k];
  }
  return {
    ...env,
    HOME: '/nonexistent',
    GIT_CONFIG_NOSYSTEM: '1',
    GIT_CONFIG_GLOBAL: process.platform === 'win32' ? 'NUL' : '/dev/null',
    GIT_ATTR_NOSYSTEM: '1',
    GIT_TERMINAL_PROMPT: '0',
    ...extra,
  };
}

// safe.directory: files that the agent's user created do not belong to us.
const OPTS = ['-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false', '-c', 'gc.auto=0',
  '-c', 'core.autocrlf=false', '-c', 'core.eol=lf', '-c', 'core.longpaths=true', '-c', 'diff.renames=false', '-c', 'safe.directory=*'];

/** Run git in a repository of the harness. */
export function trustedGit(repo, args, { env, timeout = 300_000, encoding = 'utf8' } = {}) {
  return new Promise((resolve, reject) => {
    execFile('git', [...OPTS, `--git-dir=${repo}`, ...args], {
      env: trustedEnv(env), timeout, encoding, maxBuffer: 64 * 1024 * 1024, windowsHide: true,
    }, (err, stdout, stderr) => {
      if (err) reject(Object.assign(new Error(String(stderr || err.message).trim().slice(0, 500)), { code: err.code }));
      else resolve(stdout);
    });
  });
}

/** Remember the commit that the agent starts from. */
export async function setBase(repo, sha) {
  await trustedGit(repo, ['update-ref', BASE_REF, sha]);
}

export async function getBase(repo) {
  return (await trustedGit(repo, ['rev-parse', '--verify', `${BASE_REF}^{commit}`])).trim();
}

const nul = (s) => s.split('\0').filter(Boolean);

/**
 * Commit what the checkout holds now on top of the base.
 *
 * @param {{repo: string, dir: string, message?: string}} opts
 * @returns {Promise<{base: string, commit: string, tree: string, diffAdded: number, diffDeleted: number,
 *   files: {path: string, status: 'A'|'M'|'D'|'T', mode: string}[], unsupported: string[]}>}
 */
export async function snapshot({ repo, dir, message = 'AEGIS work item' }) {
  const base = await getBase(repo);
  const index = join(repo, `index-${randomBytes(6).toString('hex')}`);
  const env = { GIT_INDEX_FILE: index, GIT_WORK_TREE: dir };
  try {
    await trustedGit(repo, ['read-tree', base], { env });
    await trustedGit(repo, ['add', '--all', '--', '.'], { env });
    const tree = (await trustedGit(repo, ['write-tree'], { env })).trim();
    const who = {};
    for (const role of ['AUTHOR', 'COMMITTER']) for (const [k, v] of Object.entries(HARNESS)) who[`GIT_${role}_${k}`] = v;
    const commit = (await trustedGit(repo, ['commit-tree', tree, '-p', base, '-m', message], { env: who })).trim();

    const files = [];
    const raw = nul(await trustedGit(repo, ['diff-tree', '-r', '-z', '--raw', base, commit]));
    for (let i = 0; i + 1 < raw.length; i += 2) {
      const [, mode, , , status] = raw[i].split(' ');
      files.push({ path: raw[i + 1], status: status[0], mode });
    }
    let diffAdded = 0;
    let diffDeleted = 0;
    for (const line of nul(await trustedGit(repo, ['diff-tree', '-r', '-z', '--numstat', base, commit]))) {
      const [added, deleted] = line.split('\t');
      diffAdded += Number(added) || 0;
      diffDeleted += Number(deleted) || 0;
    }
    // A link can point out of the repository, and a nested repository has
    // content that nobody checked.
    const unsupported = files.filter((f) => f.status !== 'D' && !/^100(644|755)$/.test(f.mode)).map((f) => f.path);
    return { base, commit, tree, files, unsupported, diffAdded, diffDeleted };
  } finally {
    await rm(index, { force: true });
  }
}

/** Write the files of a commit, or some of them, into a directory. */
export async function checkout({ repo, commit, dir, paths = ['.'] }) {
  const index = join(repo, `index-${randomBytes(6).toString('hex')}`);
  try {
    await trustedGit(repo, ['--literal-pathspecs', 'checkout', '--quiet', '--force', commit, '--', ...paths],
      { env: { GIT_INDEX_FILE: index, GIT_WORK_TREE: dir } });
  } finally {
    await rm(index, { force: true });
  }
}

/**
 * Produce an uncompressed tar Buffer of a commit (or selected paths) directly
 * from the trusted bare harness repo — zero host temp files, zero 9P I/O.
 * @param {{repo: string, commit: string, paths?: string[], timeout?: number}} opts
 * @returns {Promise<Buffer>}
 */
export function archive({ repo, commit, paths = ['.'], timeout = 120_000 }) {
  return new Promise((resolve, reject) => {
    execFile('git', [...OPTS, `--git-dir=${repo}`, '--literal-pathspecs', 'archive', '--format=tar', commit, '--', ...paths], {
      env: trustedEnv(), timeout, encoding: 'buffer', maxBuffer: 256 * 1024 * 1024, windowsHide: true,
    }, (err, stdout, stderr) => {
      if (err) reject(Object.assign(new Error(String(stderr?.toString('utf8') || err.message).trim().slice(0, 500)), { code: err.code }));
      else resolve(Buffer.isBuffer(stdout) ? stdout : Buffer.from(stdout));
    });
  });
}
