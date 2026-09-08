// node-daemon/executors/sdlc.mjs — F8 Profile B 6-stage orchestrator
//
// Stages per spec §F8.4 + arch §13.1:
//
//   1. Plan       — emit implementation_plan.md; halt on P0/P1 (Plan Approval Gate)
//   2. BlastRadius — read .codegraph for affected files/symbols
//   3. Code        — 3-iteration cap (arch §13.2); CodingAgent
//   4. Test        — invoke test runner inside worktree
//   5. PR          — gh pr create; body links ticket + run_id
//   6. Done        — release lease; preserve branch (cleanup delegated)
//
// Each stage is a standalone export so tests can drive stages in
// isolation. The orchestrator wires them together with a single
// injection seam (`deps`) so every external side-effect — lease, worktree,
// event publisher, coding agent, test runner, PR maker — is replaceable.

import { LeaseConflict } from '../lease.mjs';
import { createWorktree } from '../worktree.mjs';

/**
 * runProfileB(ticket, deps) — drive a Linear ticket through Stages 1-6.
 *
 * @param {object} ticket from parseLinearWebhook(...)
 * @param {object} deps
 *   - nodeId (string): identifier of this node-daemon (for lease ownership)
 *   - repoDir (string): absolute path to the AEGIS super_app git repo
 *   - lease: Lease instance (memory or nats)
 *   - worktree: ({repoDir, workspaceId, slug}) → {path, parentOfWorktree}
 *   - event (fn): pushes RunEvent-like records; subscribed by Admin Console
 *   - codingAgent (fn): runs the CodingAgent; returns {outcome:'green'|'red', iterations}
 *   - testRunner (fn): returns {green:boolean}
 *   - prMaker (fn): returns {url}
 *   - approvalMaker (fn): returns {decision: 'approve'|'deny', id}
 *   - blastRadiusReader (fn): returns {files:[], symbols:[]}
 *   - preserveWorktree (bool, optional): if true, do not auto-discard on exit
 *
 * @returns {object} { outcome, ... } where outcome ∈
 *   'pr_created' | 'exceeded_iteration_cap' | 'tests_failed' | 'lease_conflict' | 'worktree_failed' | 'plan_gate_denied'
 */
export async function runProfileB(ticket, deps) {
  const leaseKey = `profile_b/${ticket.id}`;
  let worktreePath = null;
  let worktreeObj = null;
  try {
    try {
      await deps.lease.acquire(leaseKey, { owner: deps.nodeId, ttlMs: 60 * 60_000 });
    } catch (err) {
      if (err instanceof LeaseConflict) return { outcome: 'lease_conflict', key: leaseKey };
      throw err;
    }
    deps.event?.({ type: 'stage.start', stage: 'worktree' });
    try {
      worktreeObj = (deps.worktree ?? createWorktree)({
        repoDir: deps.repoDir,
        workspaceId: ticket.workspaceId,
        slug: ticket.id,
      });
      worktreePath = worktreeObj.path;
    } catch (err) {
      return { outcome: 'worktree_failed', error: String(err) };
    }

    deps.event?.({ type: 'stage.start', stage: 'plan' });
    try {
      await plan(ticket, deps, worktreePath);
    } catch (err) {
      return { outcome: 'plan_gate_denied', error: String(err) };
    }

    deps.event?.({ type: 'stage.start', stage: 'blastRadius' });
    const blast = await blastRadius(ticket, deps, worktreePath);

    deps.event?.({ type: 'stage.start', stage: 'code' });
    const codeResult = await code(ticket, deps, worktreePath);
    if (codeResult.outcome === 'exceeded_iteration_cap') {
      return { outcome: 'exceeded_iteration_cap', iterations: codeResult.iterations };
    }

    deps.event?.({ type: 'stage.start', stage: 'test' });
    const testResult = await testStage(ticket, deps, worktreePath);
    if (!testResult.green) {
      return { outcome: 'tests_failed', iterations: codeResult.iterations };
    }

    deps.event?.({ type: 'stage.start', stage: 'pr' });
    return await pr(ticket, deps, worktreePath);
  } finally {
    await deps.lease.release(leaseKey);
  }
}

// Stub stage functions; Tasks 6-9 fill in real behavior. Each accepts
// (ticket, deps, worktreePath).
export async function plan(_ticket, _deps, _worktreePath) {}
export async function blastRadius(_ticket, _deps, _worktreePath) {
  return { files: [], symbols: [] };
}
export async function code(_ticket, _deps, _worktreePath) {
  return { outcome: 'green', iterations: 1 };
}
export async function testStage(_ticket, _deps, _worktreePath) {
  return { green: true };
}
export async function pr(_ticket, _deps, _worktreePath) {
  return { outcome: 'pr_created', url: 'https://example/pr/1' };
}

export { LeaseConflict };
