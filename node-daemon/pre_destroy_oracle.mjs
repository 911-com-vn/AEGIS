// node-daemon/pre_destroy_oracle.mjs — [911-687][M2.1] Pre-destroy commit
// reachability oracle (vmCommitsOnRemotes), StopAndRetain and tri-state liveness.
//
// A VM/container must never be destroyed while work exists only inside it:
// commits not reachable from any remote, or a dirty working tree. The oracle
// is fail-closed: any git inspection error means "retain", never "destroy".

import { execFile } from 'node:child_process';

const GIT_TIMEOUT_MS = 30_000;
const MAX_BUFFER = 8 * 1024 * 1024;

export const STOP_AND_RETAIN = 'stop_and_retain';
export const DESTROY = 'destroy';

function defaultExecGit(args, cwd) {
  return new Promise((resolve, reject) => {
    execFile('git', args, { cwd, timeout: GIT_TIMEOUT_MS, maxBuffer: MAX_BUFFER, windowsHide: true }, (err, stdout) => {
      if (err) return reject(err);
      resolve(String(stdout));
    });
  });
}

const splitLines = (out) => String(out).split('\n').map((l) => l.trim()).filter(Boolean);

function parseDirtyFiles(statusOut) {
  return String(statusOut).split('\n').filter(Boolean).map((line) => {
    // Porcelain v1: XY <path>, or "XY <old> -> <new>" for renames/copies.
    const entry = line.slice(3);
    const arrow = entry.indexOf(' -> ');
    return (arrow >= 0 ? entry.slice(arrow + 4) : entry).trim().replace(/^"(.*)"$/, '$1');
  }).filter(Boolean);
}

const retain = (reason, unpushedCommits = [], dirtyFiles = []) => ({
  safeToDestroy: false, action: STOP_AND_RETAIN, unpushedCommits, dirtyFiles, reason,
});

/**
 * Pre-destroy oracle. Returns { safeToDestroy, action, unpushedCommits, dirtyFiles, reason }.
 * opts.execGit(args, cwd) -> Promise<string> is injectable for deterministic tests.
 */
export async function checkVmCommitsOnRemotes(repoDir, opts = {}) {
  const execGit = typeof opts.execGit === 'function' ? opts.execGit : defaultExecGit;
  if (typeof repoDir !== 'string' || repoDir.length === 0) {
    return retain('git_error: repoDir is required');
  }
  let unpushedCommits;
  let dirtyFiles;
  try {
    unpushedCommits = splitLines(await execGit(['rev-list', 'HEAD', '--not', '--remotes'], repoDir));
    dirtyFiles = parseDirtyFiles(await execGit(['status', '--porcelain'], repoDir));
  } catch (err) {
    const msg = String(err && err.message ? err.message : err).split('\n')[0].slice(0, 200);
    return retain(`git_error: ${msg}`);
  }
  if (unpushedCommits.length > 0) {
    return retain(`unpushed_commits: ${unpushedCommits.length} commit(s) not reachable from any remote`, unpushedCommits, dirtyFiles);
  }
  if (dirtyFiles.length > 0) {
    return retain(`dirty_worktree: ${dirtyFiles.length} file(s) with uncommitted changes`, unpushedCommits, dirtyFiles);
  }
  return { safeToDestroy: true, action: DESTROY, unpushedCommits, dirtyFiles, reason: 'clean: no unpushed commits and no dirty files' };
}

/**
 * Tri-state liveness. Returns { state, liveness, allowAutoRedispatch, reason }.
 * Only an explicit ownerGoneProof, or a pure read-only/idempotent run, allows
 * auto-redispatch after a lost heartbeat.
 */
export function classifyRunLiveness({ heartbeatFresh = false, ownerGoneProof = false, sideEffects = true } = {}) {
  let state;
  if (heartbeatFresh === true) {
    state = 'LIVE';
  } else if (sideEffects === false || ownerGoneProof === true) {
    state = 'EXITED';
  } else {
    state = 'ORPHANED_UNVERIFIABLE';
  }
  return {
    state,
    liveness: state,
    allowAutoRedispatch: state === 'EXITED',
    reason: state === 'LIVE' ? 'heartbeat fresh'
      : state === 'EXITED' ? (ownerGoneProof === true ? 'owner gone proven' : 'read-only/idempotent run')
        : 'heartbeat lost without owner-gone proof on a side-effecting run',
  };
}
