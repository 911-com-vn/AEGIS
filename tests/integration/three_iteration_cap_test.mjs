// tests/integration/three_iteration_cap_test.mjs — F8 Task 10.3
//
// Arch §13.2: coding loop stops at 3 iterations; 4th+ rejected.
// Run the full Profile B orchestrator with a coding agent that
// always returns 'red'; the outcome must be 'exceeded_iteration_cap'.

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, writeFileSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { execFileSync } from 'node:child_process';
import { runProfileB } from '../../node-daemon/executors/sdlc.mjs';
import { createLease } from '../../node-daemon/lease.mjs';
import { createWorktree } from '../../node-daemon/worktree.mjs';

function makeRepo() {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-3cap-'));
  execFileSync('git', ['init', '-q', dir]);
  execFileSync('git', ['-C', dir, 'config', 'user.email', 'a@a']);
  execFileSync('git', ['-C', dir, 'config', 'user.name', 'a']);
  writeFileSync(join(dir, 'README.md'), '# a');
  execFileSync('git', ['-C', dir, 'add', '.']);
  execFileSync('git', ['-C', dir, 'commit', '-q', '-m', 'init']);
  return dir;
}

const ticket = {
  id: 'ENG-3IT', title: 't', body: 'b', priority: 2, baseBranch: 'main',
  url: '', workspaceId: 'ws_x',
};

test('coding loop rejects iteration 4 (cap=3)', async () => {
  const repo = makeRepo();
  const events = [];
  try {
    let iterationCalls = 0;
    const result = await runProfileB(ticket, {
      nodeId: 'n1',
      repoDir: repo,
      lease: createLease({ backend: 'memory' }),
      worktree: createWorktree,
      event: (e) => events.push(e),
      // CodingAgent ALWAYS returns red; iterate up to MAX_ITERATIONS (3).
      codingAgent: async ({ iteration }) => { iterationCalls += 1; return { outcome: 'red' }; },
      testRunner: async () => ({ green: true }),
      prMaker: async () => ({ url: 'should-not-fire' }),
      blastRadiusReader: async () => ({ files: [], symbols: [] }),
      approvalMaker: async () => ({ decision: 'approve', id: 'apr_x' }),
      planApprovalPriorities: [],
    });
    assert.equal(result.outcome, 'exceeded_iteration_cap');
    assert.equal(result.iterations, 3);
    assert.equal(iterationCalls, 3);
    assert.ok(!events.find((e) => e.type === 'pr.created'), 'PR must NOT be created when cap hits');
  } finally {
    try { rmSync(repo, { recursive: true, force: true }); } catch {}
  }
});
