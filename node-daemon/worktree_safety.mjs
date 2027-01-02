// node-daemon/worktree_safety.mjs — [911-691][M2.5]
// CoW Worktree Seeding (APFS clonefile / Linux Btrfs-XFS FICLONE with 100%
// fallback to git worktree add) and Hidden skip-worktree / assume-unchanged
// edit protection before worktree removal (Orca ORC-14 & ORC-17).
//
// R14 boundary: this module is pure/injectable — callers from allowlisted
// execution modules (worktree/executors/agent-run) pass `runExec`.

import fs from 'node:fs';

export class HiddenEditsError extends Error {
  constructor(worktreePath, entries) {
    const list = entries.map((e) => `${e.flag}:${e.path}`).join(', ');
    super(`refusing to remove worktree ${worktreePath}: hidden edits detected (${list})`);
    this.name = 'HiddenEditsError';
    this.code = 'HIDDEN_EDITS_REFUSED';
    this.worktreePath = worktreePath;
    this.entries = entries;
  }
}

/**
 * Inspect tracked files marked with skip-worktree ('S') or assume-unchanged ('h')
 * via `git ls-files -v`. Returns entries that are flagged and (unless strict=true)
 * have local working-tree modifications compared to HEAD/index.
 */
export function detectHiddenEdits(worktreePath, { runExec, strict = false } = {}) {
  if (typeof runExec !== 'function') {
    throw new TypeError('detectHiddenEdits requires an injected runExec function (R14 boundary)');
  }
  const raw = runExec('git', ['ls-files', '-v'], {
    cwd: worktreePath,
    encoding: 'utf8',
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  const hidden = [];
  for (const line of String(raw || '').split(/\r?\n/)) {
    if (line.length < 3) continue;
    const flag = line[0];
    if (flag !== 'S' && flag !== 'h') continue;
    const filePath = line.slice(2).trim();
    if (!filePath) continue;
    if (strict) {
      hidden.push({ flag, path: filePath });
      continue;
    }
    // Verify whether the flagged file actually differs from HEAD blob.
    try {
      const headBlob = runExec('git', ['show', `HEAD:${filePath}`], {
        cwd: worktreePath,
        stdio: ['ignore', 'pipe', 'pipe'],
      });
      const diskBuf = fs.readFileSync(`${worktreePath}/${filePath}`);
      if (!Buffer.isBuffer(headBlob) || !diskBuf.equals(headBlob)) {
        hidden.push({ flag, path: filePath });
      }
    } catch {
      // Fail-closed: if we cannot prove it matches HEAD, treat as modified.
      hidden.push({ flag, path: filePath });
    }
  }
  return hidden;
}

/**
 * Guard called before removing a git worktree: refuses deletion if any tracked
 * file carries a hidden skip-worktree ('S') or assume-unchanged ('h') edit.
 */
export function refuseRemovalWithHiddenEdits(worktreePath, opts = {}) {
  const entries = detectHiddenEdits(worktreePath, opts);
  if (entries.length > 0) {
    throw new HiddenEditsError(worktreePath, entries);
  }
  return { ok: true, checked: true };
}

/**
 * Attempt zero-C-dependency CoW worktree seeding:
 *  - macOS (APFS): `cp -c -R srcDir dstDir`
 *  - Linux (Btrfs/XFS): `cp --reflink=auto -a srcDir dstDir`
 *  - Windows NTFS / ext4 / any CoW error: automatic 100% fallback to standard
 *    `git worktree add` (or injected `fallbackFn`).
 */
export function seedWorktreeWithCoW(
  srcDir,
  dstDir,
  {
    platform = process.platform,
    runExec = null,
    fallbackFn = null,
    repoDir = srcDir,
    branch = 'HEAD',
  } = {},
) {
  if (platform === 'darwin' && typeof runExec === 'function') {
    try {
      runExec('cp', ['-c', '-R', srcDir, dstDir], { stdio: 'pipe' });
      return { strategy: 'cow_clonefile', ok: true };
    } catch {
      // Fall through to standard git worktree add.
    }
  } else if (platform === 'linux' && typeof runExec === 'function') {
    try {
      runExec('cp', ['--reflink=auto', '-a', srcDir, dstDir], { stdio: 'pipe' });
      return { strategy: 'cow_ficlone', ok: true };
    } catch {
      // Fall through to standard git worktree add.
    }
  }

  if (typeof fallbackFn === 'function') {
    fallbackFn(srcDir, dstDir);
    return { strategy: 'git_worktree_fallback', ok: true };
  }
  if (typeof runExec !== 'function') {
    throw new TypeError('seedWorktreeWithCoW requires runExec or fallbackFn (R14 boundary)');
  }
  runExec('git', ['worktree', 'add', '--detach', dstDir, branch], {
    cwd: repoDir,
    stdio: 'pipe',
  });
  return { strategy: 'git_worktree_fallback', ok: true };
}
