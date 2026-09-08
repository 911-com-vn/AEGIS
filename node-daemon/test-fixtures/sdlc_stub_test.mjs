// node-daemon/test-fixtures/sdlc_stub_test.mjs — F8 Profile B skeleton test
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, writeFileSync, rmSync, existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execFileSync } from 'node:child_process';
import { runProfileB, LeaseConflict, plan } from '../executors/sdlc.mjs';
import { createLease } from '../lease.mjs';
import { createWorktree } from '../worktree.mjs';

function makeRepo() {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-sdlc-'));
  execFileSync('git', ['init', '-q', dir]);
  execFileSync('git', ['-C', dir, 'config', 'user.email', 'a@a']);
  execFileSync('git', ['-C', dir, 'config', 'user.name', 'a']);
  writeFileSync(join(dir, 'README.md'), '# a\n');
  execFileSync('git', ['-C', dir, 'add', '.']);
  execFileSync('git', ['-C', dir, 'commit', '-q', '-m', 'init']);
  return dir;
}

function baseDeps(repo, extras = {}) {
  return {
    nodeId: 'n1',
    repoDir: repo,
    lease: createLease({ backend: 'memory' }),
    worktree: createWorktree,
    event: () => {},
    codingAgent: async () => ({ outcome: 'green', iterations: 1 }),
    testRunner: async () => ({ green: true }),
    prMaker: async () => ({ url: 'https://gh.example/pr/1' }),
    blastRadiusReader: async () => ({ files: [], symbols: [] }),
    approvalMaker: async () => ({ decision: 'approve', id: 'apr_x' }),
    planApprovalPriorities: [], // disabled in stub tests
    ...extras,
  };
}

const ticket = {
  id: 'ENG-1', title: 't', body: 'b', priority: 2, baseBranch: 'main',
  url: '', workspaceId: 'ws_x',
};

test('runs all 6 stages end-to-end with stub deps', async () => {
  const repo = makeRepo();
  const events = [];
  try {
    const result = await runProfileB(ticket, baseDeps(repo, { event: (e) => events.push(e) }));
    assert.equal(result.outcome, 'pr_created');
    const stages = events.filter((e) => e.type === 'stage.start').map((e) => e.stage);
    assert.deepEqual(stages, ['worktree', 'plan', 'blastRadius', 'code', 'test', 'pr']);
  } finally {
    try { rmSync(repo, { recursive: true, force: true }); } catch {}
  }
});

test('lease conflict surfaces outcome=lease_conflict', async () => {
  const repo = makeRepo();
  const lease = createLease({ backend: 'memory' });
  await lease.acquire('profile_b/ENG-LOCK', { owner: 'pre', ttlMs: 60_000 });
  try {
    const result = await runProfileB(
      { ...ticket, id: 'ENG-LOCK' },
      baseDeps(repo, { lease }),
    );
    assert.equal(result.outcome, 'lease_conflict');
  } finally {
    try { rmSync(repo, { recursive: true, force: true }); } catch {}
  }
});

test('plan approval gate halts on P0 (priority=0) until approve', async () => {
  const wtPath = mkdtempSync(join(tmpdir(), 'aegis-plan-'));
  try {
    let gateCalls = 0;
    let lastDecision = null;
    const approve = await plan(
      { id: 'ENG-P0', priority: 0, body: 'b' },
      {
        event: () => {},
        planApprovalPriorities: [0, 1],
        approvalMaker: async (q) => {
          gateCalls += 1;
          lastDecision = q.priority === 0 ? 'approve' : 'deny';
          return { decision: lastDecision, id: 'apr_p0' };
        },
      },
      wtPath,
    );
    assert.equal(typeof approve, 'undefined');
    assert.equal(gateCalls, 1);
    assert.equal(lastDecision, 'approve');
    assert.ok(existsSync(join(wtPath, 'implementation_plan.md')));
  } finally {
    try { rmSync(wtPath, { recursive: true, force: true }); } catch {}
  }
});

test('plan approval gate: deny on P0 throws', async () => {
  const wtPath = mkdtempSync(join(tmpdir(), 'aegis-plan-deny-'));
  try {
    await assert.rejects(
      plan(
        { id: 'ENG-P0D', priority: 0, body: 'b' },
        {
          event: () => {},
          planApprovalPriorities: [0, 1],
          approvalMaker: async () => ({ decision: 'deny', id: 'apr_d' }),
        },
        wtPath,
      ),
      /plan gate denied/,
    );
  } finally {
    try { rmSync(wtPath, { recursive: true, force: true }); } catch {}
  }
});

test('plan proceeds without gate on P2 (priority=2)', async () => {
  const wtPath = mkdtempSync(join(tmpdir(), 'aegis-plan-p2-'));
  try {
    let gateCalls = 0;
    await plan(
      { id: 'ENG-P2', priority: 2, body: 'b' },
      {
        event: () => {},
        planApprovalPriorities: [0, 1],
        approvalMaker: async () => { gateCalls += 1; return { decision: 'approve' }; },
      },
      wtPath,
    );
    assert.equal(gateCalls, 0, 'P2 must NOT trigger the gate');
  } finally {
    try { rmSync(wtPath, { recursive: true, force: true }); } catch {}
  }
});
