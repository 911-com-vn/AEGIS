// node-daemon/container_reaper.mjs — Label-gated orphan Docker container reaper
// & 2-level worktree garbage collector (WS1: AEGIS Self-Protection).
//
// Safety invariant: ONLY touches containers carrying BOTH:
//   aegis.managed=true AND aegis.node_id=<currentNodeId>
// Co-located host containers (aegis-pg, aegis-redis, superapp-redis, etc.) and
// containers belonging to sibling local node daemons are NEVER touched.

import { existsSync, readdirSync } from 'node:fs';
import { join } from 'node:path';
import { pruneStaleWorktrees } from './disk_cleanup.mjs';

export const DEFAULT_CONTAINER_MAX_TTL_MS = 35 * 60 * 1000; // 35m hard ceiling
export const DEFAULT_REAPER_INTERVAL_MS = 2 * 60 * 1000;    // 2m periodic sweep
export const DEFAULT_WORKTREE_GC_INTERVAL_MS = 15 * 60 * 1000; // 15m disk GC
export const DEFAULT_WORKTREE_MAX_BYTES = 4 * 1024 * 1024 * 1024; // 4 GiB

const DEAD_STATES = new Set(['exited', 'dead', 'created']);

/**
 * Parse AEGIS_CONTAINER_MAX_TTL_MS (clamped to [5m, 6h]).
 * @param {Record<string, string|undefined>} [env]
 */
export function parseContainerMaxTtlMs(env = process.env) {
  const raw = Number(env?.AEGIS_CONTAINER_MAX_TTL_MS);
  if (!Number.isFinite(raw) || raw <= 0) return DEFAULT_CONTAINER_MAX_TTL_MS;
  return Math.max(5 * 60 * 1000, Math.min(6 * 60 * 60 * 1000, Math.trunc(raw)));
}

/**
 * Parse AEGIS_WORKTREE_MAX_BYTES (clamped to [256 MiB, 128 GiB]).
 * @param {Record<string, string|undefined>} [env]
 */
export function parseWorktreeMaxBytes(env = process.env) {
  const raw = Number(env?.AEGIS_WORKTREE_MAX_BYTES);
  if (!Number.isFinite(raw) || raw <= 0) return DEFAULT_WORKTREE_MAX_BYTES;
  return Math.max(256 * 1024 * 1024, Math.min(128 * 1024 * 1024 * 1024, Math.trunc(raw)));
}

/**
 * Parse tab-delimited `docker ps -a --format` lines produced by reapOrphanContainers.
 * @param {string} stdout
 */
export function parseManagedContainerLines(stdout) {
  if (!stdout || typeof stdout !== 'string') return [];
  const out = [];
  for (const rawLine of stdout.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line) continue;
    const parts = line.split('\t');
    const [id = '', name = '', state = '', runId = '', expiresAtRaw = '', kind = ''] = parts;
    if (!id) continue;
    const expiresAtMs = Number(expiresAtRaw);
    out.push({
      id: id.trim(),
      name: name.trim(),
      state: state.trim().toLowerCase(),
      runId: runId.trim(),
      expiresAtMs: Number.isFinite(expiresAtMs) && expiresAtMs > 0 ? expiresAtMs : 0,
      kind: kind.trim().toLowerCase(),
    });
  }
  return out;
}

/**
 * Decide whether a managed container belonging to this node should be reaped.
 * @param {ReturnType<typeof parseManagedContainerLines>[number]} container
 * @param {{ activeRunIds: Set<string>, activeWarmNames: Set<string>, nowMs: number }} ctx
 * @returns {{ reap: boolean, reason: string }}
 */
export function evaluateReapCandidate(container, { activeRunIds, activeWarmNames, nowMs }) {
  const isWarm = container.runId === 'warmpool' || container.kind === 'warmpool';
  const isActiveRun = Boolean(container.runId) && activeRunIds.has(container.runId);
  const isActiveWarm = isWarm && activeWarmNames.has(container.name);

  if (container.expiresAtMs > 0 && nowMs > container.expiresAtMs) {
    return { reap: true, reason: 'ttl_expired' };
  }
  if (DEAD_STATES.has(container.state) && !isActiveRun && !isActiveWarm) {
    return { reap: true, reason: `dead_state:${container.state}` };
  }
  if (isWarm) {
    if (!isActiveWarm) {
      return { reap: true, reason: 'orphan_warmpool' };
    }
    return { reap: false, reason: 'active_warmpool' };
  }
  if (!isActiveRun) {
    return { reap: true, reason: 'orphan_run' };
  }
  return { reap: false, reason: 'active_run' };
}

/**
 * Sweep orphaned, dead, or TTL-expired containers owned by `nodeId`.
 * @param {{
 *   nodeId: string,
 *   activeRunIds?: Set<string>|string[],
 *   activeWarmNames?: Set<string>|string[],
 *   nowMs?: number,
 *   runDockerCapture: (args: string[]) => Promise<{ok: boolean, stdout?: string, error?: string}>,
 * }} opts
 */
export async function reapOrphanContainers({
  nodeId,
  activeRunIds = new Set(),
  activeWarmNames = new Set(),
  nowMs = Date.now(),
  runDockerCapture,
}) {
  const cleanNodeId = String(nodeId || '').trim();
  if (!cleanNodeId || typeof runDockerCapture !== 'function') {
    return { reaped: [], skipped: [], errors: [] };
  }
  const activeRuns = activeRunIds instanceof Set ? activeRunIds : new Set(activeRunIds || []);
  const activeWarms = activeWarmNames instanceof Set ? activeWarmNames : new Set(activeWarmNames || []);

  const psArgs = [
    'ps', '-a',
    '--filter', 'label=aegis.managed=true',
    '--filter', `label=aegis.node_id=${cleanNodeId}`,
    '--format', '{{.ID}}\t{{.Names}}\t{{.State}}\t{{.Label "aegis.run_id"}}\t{{.Label "aegis.expires_at"}}\t{{.Label "aegis.kind"}}',
  ];
  const psRes = await runDockerCapture(psArgs);
  if (!psRes?.ok) {
    return { reaped: [], skipped: [], errors: [{ step: 'ps', error: psRes?.error || 'docker ps failed' }] };
  }

  const containers = parseManagedContainerLines(psRes.stdout || '');
  const reaped = [];
  const skipped = [];
  const errors = [];

  for (const c of containers) {
    const decision = evaluateReapCandidate(c, {
      activeRunIds: activeRuns,
      activeWarmNames: activeWarms,
      nowMs,
    });
    if (!decision.reap) {
      skipped.push({ id: c.id, name: c.name, reason: decision.reason });
      continue;
    }
    const rmRes = await runDockerCapture(['rm', '-f', c.id]);
    if (rmRes?.ok) {
      reaped.push({ id: c.id, name: c.name, runId: c.runId, reason: decision.reason });
    } else {
      errors.push({ step: 'rm', id: c.id, name: c.name, error: rmRes?.error || 'docker rm failed' });
    }
  }
  return { reaped, skipped, errors };
}

/**
 * Prune stale 2-level git worktrees under `<worktreeRoot>/<workspaceId>/<slug>`
 * using `pruneStaleWorktrees` per workspace directory, then run `git worktree prune`
 * so `.git/worktrees/*` admin refs stay consistent.
 *
 * @param {{
 *   worktreeRoot: string,
 *   maxBytes?: number,
 *   activeKeys?: string[],
 *   repoDir?: string,
 *   runGit?: (args: string[]) => Promise<{ok: boolean, error?: string}>,
 * }} opts
 */
export async function pruneWorkspaceWorktrees({
  worktreeRoot,
  maxBytes = DEFAULT_WORKTREE_MAX_BYTES,
  activeKeys = [],
  repoDir = '',
  runGit = null,
}) {
  if (!worktreeRoot || !existsSync(worktreeRoot)) {
    return { removed: [], kept: [], totalBytes: 0, gitPruned: false };
  }
  const wsDirs = readdirSync(worktreeRoot, { withFileTypes: true }).filter((d) => d.isDirectory());
  if (wsDirs.length === 0) {
    return { removed: [], kept: [], totalBytes: 0, gitPruned: false };
  }
  // Divide budget evenly across workspaces (floor 128 MiB per workspace) so a
  // single workspace cannot crowd out another's recent worktrees.
  const perWsMax = Math.max(128 * 1024 * 1024, Math.floor(maxBytes / wsDirs.length));
  const removed = [];
  const kept = [];
  let totalBytes = 0;

  for (const ws of wsDirs) {
    const wsPath = join(worktreeRoot, ws.name);
    const res = pruneStaleWorktrees({
      rootDir: wsPath,
      maxBytes: perWsMax,
      activeKeys,
    });
    for (const r of res.removed) removed.push(`${ws.name}/${r}`);
    for (const k of res.kept) kept.push(`${ws.name}/${k}`);
    totalBytes += res.totalBytes;
  }

  let gitPruned = false;
  if (removed.length > 0 && repoDir && typeof runGit === 'function') {
    try {
      const gr = await runGit(['-C', repoDir, 'worktree', 'prune']);
      gitPruned = Boolean(gr?.ok);
    } catch {
      gitPruned = false;
    }
  }
  return { removed, kept, totalBytes, gitPruned };
}
