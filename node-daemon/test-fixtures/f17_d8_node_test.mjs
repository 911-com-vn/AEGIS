import test from 'node:test';
import assert from 'node:assert/strict';
import { mkdtempSync, rmSync, mkdirSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { resolveStatusPrecedence } from '../osc7501_precedence.mjs';
import { runToolHookFailOpen } from '../interceptors/tool_hook_gate.mjs';
import { appendHookSpool, drainHookSpool } from '../hook_spool.mjs';
import { analyzeWorkspaceDisk } from '../disk_analysis.mjs';
import { inspectWorkspaceKind } from '../folder_workspace.mjs';
import { createOwnedResourceTracker } from '../owned_runtime_cleanup.mjs';
import { mergePathSegments } from '../windows_path_merge.mjs';
import { createBreadcrumbRing } from '../crash_breadcrumbs.mjs';

// Production timers are unref'ed on purpose. Keep the loop alive while a test
// waits on one, or node cancels every test still pending.
import { before as keepBefore, after as keepAfter } from 'node:test';
let keepAlive;
keepBefore(() => { keepAlive = setInterval(() => {}, 1000); });
keepAfter(() => clearInterval(keepAlive));

test('F17-Δ8 node suite (#51, #53, #59, #82, #83, #84, #90, #95)', async () => {
  assert.equal(resolveStatusPrecedence({ hookState: 'working', hookTs: 1000, oscState: 'idle', oscTs: 5000, now: 60_000 }).source, 'hook');
  assert.equal(resolveStatusPrecedence({ hookState: 'working', hookTs: 1000, oscState: 'idle', oscTs: 150_000, now: 160_000 }).source, 'osc7501');

  assert.deepEqual(await runToolHookFailOpen(() => { throw new Error('boom'); }, 100), {});
  assert.deepEqual(await runToolHookFailOpen(() => new Promise(() => {}), 20), {});
  assert.deepEqual(await runToolHookFailOpen(() => ({ deny: true }), 100), { deny: true });

  const dir = mkdtempSync(join(tmpdir(), 'aegis-d8-'));
  try {
    const spool = join(dir, 'hooks.ndjson');
    appendHookSpool(spool, { ev: 1 });
    appendHookSpool(spool, { ev: 2 });
    assert.deepEqual(drainHookSpool(spool), [{ ev: 1 }, { ev: 2 }]);
    assert.deepEqual(drainHookSpool(spool), []);

    mkdirSync(join(dir, 'wt-a'), { recursive: true });
    writeFileSync(join(dir, 'wt-a', 'f.bin'), 'hello world');
    assert.equal(analyzeWorkspaceDisk(dir)[0].bytes, 11);
    assert.equal(inspectWorkspaceKind(dir).kind, 'folder');
    mkdirSync(join(dir, '.git'));
    assert.equal(inspectWorkspaceKind(dir).kind, 'git');
  } finally {
    rmSync(dir, { recursive: true, force: true });
  }

  const order = [];
  const own = createOwnedResourceTracker();
  own.register('a', () => order.push('a'));
  own.register('b', () => order.push('b'));
  assert.equal((await own.cleanupAll()).ok, true);
  assert.deepEqual(order, ['b', 'a']);

  assert.equal(mergePathSegments('C:\\Bin;c:\\bin\\;D:\\Tools', ['C:\\BIN'], { platform: 'win32' }), 'C:\\BIN;D:\\Tools');

  const ring = createBreadcrumbRing(2);
  ring.add('a', '1'); ring.add('b', '2'); ring.add('c', '3');
  assert.equal(ring.snapshot().length, 2);
  assert.equal(ring.snapshot()[0].category, 'b');
});
