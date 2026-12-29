// The worker image confines the agent with Landlock when the node asks for it
// (AEGIS_AGENT_LANDLOCK=1). Needs Docker and the built image.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { mkdtempSync, mkdirSync, writeFileSync, chmodSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { buildAgentRunArgs } from '../../node-daemon/container.mjs';

const IMAGE = process.env.AEGIS_WORKER_IMAGE || 'company/aegis-worker:v2.0';

// What a job in the container can do, one line per attempt.
const PROBE = `
try() { if sh -c "$2" >/dev/null 2>&1; then echo "$1: yes"; else echo "$1: no"; fi; }
s=/home/agent/.sessions
try other-run-read "cat $s/daemon.log"
try other-run-write "echo x >> $s/daemon.log"
try list-sessions "ls $s"
try own-hooks "echo x >> $s/hooks/own.ndjson"
try workspace "echo x > w && mv w w2"
try tmp "echo x > /tmp/a && mkdir /tmp/d && mv /tmp/a /tmp/d/a"
try var-tmp "printf '#!/bin/sh\\n' > /var/tmp/p && chmod +x /var/tmp/p && /var/tmp/p"
try dev "echo x > /dev/null && echo x > /dev/stderr"
try run-node "node -e 0"
`;

function probe(env) {
  const root = mkdtempSync(join(tmpdir(), 'aegis-ll-'));
  const sessions = join(root, 'sessions');
  const workspace = join(root, 'ws');
  mkdirSync(join(sessions, 'hooks'), { recursive: true });
  mkdirSync(workspace);
  writeFileSync(join(sessions, 'daemon.log'), 'another run\n');
  // The container runs as another user than the test.
  for (const p of [root, sessions, join(sessions, 'hooks'), workspace]) chmodSync(p, 0o777);
  chmodSync(join(sessions, 'daemon.log'), 0o666);

  const args = buildAgentRunArgs({
    name: `aegis-ll-${process.pid}-${Date.now()}`,
    image: IMAGE,
    workspaceMount: `${workspace}:/app/workspaces`,
    agentSessionsMount: `${sessions}:/home/agent/.sessions`,
    network: 'none',
    env,
  });
  // Instead of agent-run.mjs, which needs a model: wrap the probe the same way.
  args.splice(args.length - 2, 2, 'node', '--input-type=module', '-e', `
    import { sandboxed } from '/app/agent_sandbox.mjs';
    import { spawnSync } from 'node:child_process';
    const c = sandboxed('sh', ['-c', ${JSON.stringify(PROBE)}], '/app/workspaces', process.env);
    const r = spawnSync(c.command, c.args, { cwd: '/app/workspaces', stdio: 'inherit' });
    process.exit(r.status ?? 1);
  `);
  const r = spawnSync('docker', args, { encoding: 'utf8', timeout: 120_000 });
  assert.equal(r.status, 0, r.stderr);
  return Object.fromEntries(r.stdout.trim().split('\n').map((l) => l.split(': ')));
}

test('without the setting a job reaches the whole sessions volume', () => {
  const got = probe({ AEGIS_HOOK_EVENTS: '/home/agent/.sessions/hooks/own.ndjson' });
  assert.equal(got['other-run-read'], 'yes');
  assert.equal(got['other-run-write'], 'yes');
});

test('with Landlock a job reaches only its own files, and still works', () => {
  const got = probe({ AEGIS_AGENT_LANDLOCK: '1', AEGIS_HOOK_EVENTS: '/home/agent/.sessions/hooks/own.ndjson' });
  assert.deepEqual(got, {
    'other-run-read': 'no', 'other-run-write': 'no', 'list-sessions': 'no',
    'own-hooks': 'yes', workspace: 'yes', tmp: 'yes', 'var-tmp': 'yes', dev: 'yes', 'run-node': 'yes',
  });
});
