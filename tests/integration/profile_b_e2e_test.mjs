// tests/integration/profile_b_e2e_test.mjs — F8 Task 10.4
//
// Full Profile B SDLC loop E2E (per spec §F8.2 demo):
//   - Mocked Linear ticket (P2, no Plan Approval Gate)
//   - Mocked Lease (memory backend)
//   - Real git repo + worktree (real git CLI)
//   - Mocked CodingAgent → green tests on iteration 1
//   - Mocked Test runner → green
//   - Mocked PR maker → URL
//
// Asserts: outcome='pr_created', URL is reported, and at least 6 stage
// events fire (one per stage per spec §F8.4).

import { test } from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, writeFileSync, rmSync, existsSync, readFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { execFileSync } from 'node:child_process';
import { runProfileB } from '../../node-daemon/executors/sdlc.mjs';
import { createLease } from '../../node-daemon/lease.mjs';
import { createWorktree } from '../../node-daemon/worktree.mjs';

function parentOf(p) { return dirname(p); }

function makeRepo() {
  const dir = mkdtempSync(join(tmpdir(), 'aegis-e2e-'));
  execFileSync('git', ['init', '-q', dir]);
  execFileSync('git', ['-C', dir, 'config', 'user.email', 'a@a']);
  execFileSync('git', ['-C', dir, 'config', 'user.name', 'a']);
  writeFileSync(join(dir, 'README.md'), '# e2e\n');
  execFileSync('git', ['-C', dir, 'add', '.']);
  execFileSync('git', ['-C', dir, 'commit', '-q', '-m', 'init']);
  return dir;
}

const ticket = {
  id: 'ENG-E2E', title: 'demo', body: 'b', priority: 2, baseBranch: 'main',
  url: '', workspaceId: 'ws_x',
};

test('full SDLC loop E2E — mocked ticket → draft PR', async () => {
  const repo = makeRepo();
  const events = [];
  try {
    const result = await runProfileB(ticket, {
      nodeId: 'n1',
      repoDir: repo,
      lease: createLease({ backend: 'memory' }),
      worktree: createWorktree,
      event: (e) => events.push(e),
      codingAgent: async () => ({ outcome: 'green', iterations: 1 }),
      testRunner: async () => ({ green: true }),
      prMaker: async () => ({ url: 'https://gh.example/pr/42' }),
      blastRadiusReader: async () => ({ files: [], symbols: [] }),
      approvalMaker: async () => ({ decision: 'approve', id: 'apr_x' }),
      planApprovalPriorities: [],
    });
    assert.equal(result.outcome, 'pr_created');
    assert.equal(result.url, 'https://gh.example/pr/42');
    // 6 stage.start events fire (worktree + plan + blastRadius + code + test + pr)
    const stages = events.filter((e) => e.type === 'stage.start').map((e) => e.stage);
    assert.deepEqual(stages, ['worktree', 'plan', 'blastRadius', 'code', 'test', 'pr']);
    // Plan file was written to the worktree
    const wtPath = join(parentOf(repo), '.aegis-worktrees', ticket.workspaceId, ticket.id);
    assert.ok(existsSync(join(wtPath, 'implementation_plan.md')));
    // pr.created event published
    const prEvt = events.find((e) => e.type === 'pr.created');
    assert.ok(prEvt);
    assert.equal(prEvt.url, 'https://gh.example/pr/42');
    assert.equal(prEvt.ticket, ticket.id);
    // cleanup worktree
    try { execFileSync('git', ['-C', repo, 'worktree', 'remove', '--force', wtPath], { stdio: 'ignore' }); } catch {}
  } finally {
    try { rmSync(repo, { recursive: true, force: true }); } catch {}
  }
});
