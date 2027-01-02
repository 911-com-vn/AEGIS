// node-daemon/worktree.mjs — F8 Profile B worktree (per arch §13.3)
//
// Sibling layout, never nested:
//
//   <repo_parent>/.aegis-worktrees/<workspace_id>/<slug>/
//
// `git worktree add --detach` for the initial create (branch happens
// later, post-Plan-Approval). Worktree is reusable on retry — same
// path returns `reused: true` when present.

import { execFile, execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, rmSync } from 'node:fs';
import { mkdir, rm } from 'node:fs/promises';
import { dirname, join, resolve } from 'node:path';
import { promisify } from 'node:util';
import { createWorktreeTrustStore } from './worktree_trust.mjs';

const execFileAsync = promisify(execFile);
import { inspectWorkspaceKind } from './folder_workspace.mjs';
import { buildArchiveHookEnv } from './archive_hook_env.mjs';
import { isPathInsideWorkspace } from './workspace_sandbox_guard.mjs';
import { createKeyedSerializer } from './concurrency_wave_h.mjs';

const defaultTrustStore = createWorktreeTrustStore(
  String(process.env.AEGIS_TRUSTED_WORKTREES ?? '')
    .split(',')
    .map((s) => s.trim())
    .filter(Boolean),
);
const worktreeSerializer = createKeyedSerializer();

export function serializeWorktreeOp(key, fn) {
  return worktreeSerializer(String(key || 'default'), fn);
}

/**
 * runGitAsync(args, cwd) → Promise<string> — [911-687][M2.1]
 *
 * Single home for read-only git inspection from node-daemon top-level modules
 * (R14 boundary: git, not an engine spawn). Resolves stdout and rejects on a
 * non-zero exit or timeout so callers can fail closed.
 */
export async function runGitAsync(args, cwd) {
  const { stdout } = await execFileAsync('git', args, {
    cwd,
    timeout: 30_000,
    maxBuffer: 8 * 1024 * 1024,
    windowsHide: true,
  });
  return String(stdout);
}

export function canRunWorktreeSetupHooks(repoDir, trustStore = defaultTrustStore) {
  return trustStore.canRunSetupHooks(resolve(repoDir));
}

export function trustWorktreeRepo(repoDir, trustStore = defaultTrustStore) {
  trustStore.trust(resolve(repoDir));
}

export function parentOf(p) {
  return dirname(resolve(p));
}

/**
 * createWorktree({ repoDir, workspaceId, slug }) → { path, parentOfWorktree, reused, kind }
 *
 * Path layout (arch §13.3 — sibling, not nested):
 *   <repoParent>/.aegis-worktrees/<workspaceId>/<slug>/
 *
 * Non-git folder workspaces are handled cleanly via inspectWorkspaceKind without
 * forcing `git worktree add`.
 */
export function createWorktree({ repoDir, workspaceId, slug }) {
  if (!existsSync(repoDir)) {
    throw new Error(`worktree.create: repoDir not found: ${repoDir}`);
  }
  const ws = inspectWorkspaceKind(repoDir);
  if (!ws.supportsWorktrees) {
    return {
      path: ws.path,
      parentOfWorktree: parentOf(ws.path),
      reused: true,
      kind: ws.kind,
    };
  }
  const repoParent = parentOf(repoDir);
  const wtRoot = join(repoParent, '.aegis-worktrees');
  const wtParent = join(wtRoot, workspaceId);
  const wtPath = join(wtParent, slug);
  if (!isPathInsideWorkspace(wtRoot, wtPath)) {
    throw new Error(`worktree.create: unsafe worktree path escapes root: ${wtPath}`);
  }
  if (!existsSync(wtParent)) mkdirSync(wtParent, { recursive: true });
  if (existsSync(wtPath)) {
    // Reuse existing worktree if present — match idempotent retry
    // semantics from F2 dispatch.
    return { path: wtPath, parentOfWorktree: repoParent, reused: true, kind: 'git' };
  }
  execFileSync('git', ['-C', repoDir, 'worktree', 'add', '--detach', wtPath], {
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  return { path: wtPath, parentOfWorktree: repoParent, reused: false, kind: 'git' };
}

/**
 * createWorktreeAsync({ repoDir, workspaceId, slug }) → Promise<{ path, parentOfWorktree, reused, kind }>
 *
 * Non-blocking counterpart to createWorktree() that runs `git worktree add`
 * via execFileAsync so the daemon event loop stays responsive.
 */
export async function createWorktreeAsync({ repoDir, workspaceId, slug }) {
  if (!existsSync(repoDir)) {
    throw new Error(`worktree.create: repoDir not found: ${repoDir}`);
  }
  const ws = inspectWorkspaceKind(repoDir);
  if (!ws.supportsWorktrees) {
    return {
      path: ws.path,
      parentOfWorktree: parentOf(ws.path),
      reused: true,
      kind: ws.kind,
    };
  }
  const repoParent = parentOf(repoDir);
  const wtRoot = join(repoParent, '.aegis-worktrees');
  const wtParent = join(wtRoot, workspaceId);
  const wtPath = join(wtParent, slug);
  if (!isPathInsideWorkspace(wtRoot, wtPath)) {
    throw new Error(`worktree.create: unsafe worktree path escapes root: ${wtPath}`);
  }
  if (!existsSync(wtParent)) await mkdir(wtParent, { recursive: true });
  if (existsSync(wtPath)) {
    return { path: wtPath, parentOfWorktree: repoParent, reused: true, kind: 'git' };
  }
  await execFileAsync('git', ['-C', repoDir, 'worktree', 'add', '--detach', wtPath], {
    windowsHide: true,
  });
  return { path: wtPath, parentOfWorktree: repoParent, reused: false, kind: 'git' };
}

/**
 * discardWorktree({ repoDir, path, workspaceId, onArchiveHook }) — best-effort cleanup.
 * Builds minimal safe archive hook environment and removes worktree cleanly.
 */
export function discardWorktree({ repoDir, path, workspaceId = '', onArchiveHook } = {}) {
  const archiveEnv = buildArchiveHookEnv({ workspaceId, worktreePath: path, repoDir });
  if (typeof onArchiveHook === 'function') {
    try { onArchiveHook(archiveEnv); } catch { /* best effort */ }
  }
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
  return { archiveEnv };
}

/**
 * discardWorktreeAsync({ repoDir, path, workspaceId, onArchiveHook }) — non-blocking
 * best-effort cleanup using execFileAsync and fs/promises rm.
 */
export async function discardWorktreeAsync({ repoDir, path, workspaceId = '', onArchiveHook } = {}) {
  const archiveEnv = buildArchiveHookEnv({ workspaceId, worktreePath: path, repoDir });
  if (typeof onArchiveHook === 'function') {
    try { onArchiveHook(archiveEnv); } catch { /* best effort */ }
  }
  try {
    await execFileAsync('git', ['-C', repoDir, 'worktree', 'remove', '--force', path], {
      windowsHide: true,
    });
  } catch {
    /* gone */
  }
  try {
    await rm(path, { recursive: true, force: true });
  } catch {
    /* gone */
  }
  return { archiveEnv };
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
