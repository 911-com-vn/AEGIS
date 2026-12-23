// node-daemon/worktree.mjs — F8 Profile B worktree (per arch §13.3)
//
// Sibling layout, never nested:
//
//   <repo_parent>/.aegis-worktrees/<workspace_id>/<slug>/
//
// `git worktree add --detach` for the initial create (branch happens
// later, post-Plan-Approval). Worktree is reusable on retry — same
// path returns `reused: true` when present.

import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, rmSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';

export function parentOf(p) {
  return dirname(resolve(p));
}

/**
 * createWorktree({ repoDir, workspaceId, slug }) → { path, parentOfWorktree, reused }
 *
 * Path layout (arch §13.3 — sibling, not nested):
 *   <repoParent>/.aegis-worktrees/<workspaceId>/<slug>/
 *
 * Implementation: `git worktree add --detach <path>` (detached; we
 * branch only at PR stage, after human approval).
 */
export function createWorktree({ repoDir, workspaceId, slug }) {
  if (!existsSync(repoDir)) {
    throw new Error(`worktree.create: repoDir not found: ${repoDir}`);
  }
  const repoParent = parentOf(repoDir);
  const wtParent = join(repoParent, '.aegis-worktrees', workspaceId);
  const wtPath = join(wtParent, slug);
  if (!existsSync(wtParent)) mkdirSync(wtParent, { recursive: true });
  if (existsSync(wtPath)) {
    // Reuse existing worktree if present — match idempotent retry
    // semantics from F2 dispatch.
    return { path: wtPath, parentOfWorktree: repoParent, reused: true };
  }
  execFileSync('git', ['-C', repoDir, 'worktree', 'add', '--detach', wtPath], {
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  return { path: wtPath, parentOfWorktree: repoParent, reused: false };
}

/**
 * discardWorktree({ repoDir, path }) — best-effort cleanup. Failures
 * are swallowed because the worktree may have already been removed by
 * a prior run or out-of-band `git worktree prune`.
 */
export function discardWorktree({ repoDir, path }) {
  try {
    execFileSync('git', ['-C', repoDir, 'worktree', 'remove', '--force', path], {
      stdio: ['ignore', 'pipe', 'pipe'],
    });
  } catch {
    /* gone */
  }
  try {
    rmSync(path, { recursive: true, force: true });
  } catch {
    /* gone */
  }
}

// F17-Δ5 #15: Multi-Worktree Binary & State Pinning.
// Isolates staging, state, and binary version pins per (worktreePath, nodeId)
// so concurrent nodes on one host never overwrite C:\tmp\aegis-claude or each
// other's active CLI binary version.
export function worktreeEnvPaths({ worktreePath, nodeId = 'default', baseStateDir }) {
  const safeNode = String(nodeId).replace(/[^a-zA-Z0-9._-]/g, '_');
  const root = baseStateDir
    ? resolve(baseStateDir)
    : join(resolve(worktreePath), '.aegis-state');
  const nodeRoot = join(root, safeNode);
  return {
    nodeRoot,
    stageDir: join(nodeRoot, 'claude-stage'),
    stateDir: join(nodeRoot, 'state'),
    binaryPinPath: join(nodeRoot, 'provider-pins.json'),
  };
}
