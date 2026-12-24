import test from 'node:test';
import assert from 'node:assert/strict';
import { rewriteLoopbackForWsl } from '../wsl_browser_relay.mjs';
import { buildArchiveHookEnv } from '../archive_hook_env.mjs';
import { isEmulatorAllowed } from '../executors/emulator_sidecar.mjs';

test('F17-Δ10/Wave 6 node suite (#88, #89, #98)', () => {
  assert.equal(rewriteLoopbackForWsl('http://127.0.0.1:8443/admin', '172.24.0.1'), 'http://172.24.0.1:8443/admin');
  assert.equal(buildArchiveHookEnv({ workspaceId: 'ws1', worktreePath: '/wt', repoDir: '/r' }).AEGIS_HOOK_PHASE, 'archive');
  assert.equal(isEmulatorAllowed(['engine:claude']), false);
  assert.equal(isEmulatorAllowed(['cap:emulator']), true);
});
