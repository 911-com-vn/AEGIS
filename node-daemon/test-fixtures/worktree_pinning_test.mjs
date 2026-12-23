import test from 'node:test';
import assert from 'node:assert/strict';
import { worktreeEnvPaths } from '../worktree.mjs';

test('worktreeEnvPaths isolates staging, state, and pin paths per node', () => {
  const a = worktreeEnvPaths({ worktreePath: '/repo/wt1', nodeId: 'node_claude_01', baseStateDir: '/tmp/aegis' });
  const b = worktreeEnvPaths({ worktreePath: '/repo/wt1', nodeId: 'node_codex_01', baseStateDir: '/tmp/aegis' });
  assert.notEqual(a.stageDir, b.stageDir);
  assert.notEqual(a.stateDir, b.stateDir);
  assert.notEqual(a.binaryPinPath, b.binaryPinPath);
  assert.match(a.binaryPinPath, /node_claude_01/);
});
