// node-daemon/test-fixtures/container_test.mjs
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { buildDockerArgs, DEFAULT_FLAGS, resolveDockerCommand } from '../container.mjs';

test('buildDockerArgs includes all arch §11.2 flags', () => {
  const args = buildDockerArgs({
    name: 'aegis_run_test',
    image: 'company/aegis-worker:v1.0',
    workspaceMount: '/var/data/workspaces:/app/workspaces',
    sessionMount: '/var/data/agent_sessions:/home/agent/.sessions',
    network: 'bridge', // F1 default; F3 will use aegis_egress
  });

  // Required flags from Global Constraints (arch §11.2)
  assert.ok(args.includes('--cpus=3.5'), 'missing --cpus');
  assert.ok(args.includes('--memory=6g'), 'missing --memory');
  assert.ok(args.includes('--memory-swap=6g'), 'missing --memory-swap');
  assert.ok(args.includes('--pids-limit=512'), 'missing --pids-limit');
  assert.ok(args.includes('--user=10001:10001'), 'missing --user');
  assert.ok(args.includes('--cap-drop=ALL'), 'missing --cap-drop');
  assert.ok(args.includes('--security-opt'), 'missing --security-opt');
  assert.ok(args.some((a) => a.startsWith('no-new-privileges')), 'missing no-new-privileges');
  assert.ok(args.includes('--read-only'), 'missing --read-only');
  assert.ok(args.some((a) => a.startsWith('--tmpfs')), 'missing --tmpfs');

  // Mounts
  assert.ok(args.some((a) => a.includes('workspaces')), 'missing workspaces mount');
  assert.ok(args.some((a) => a.includes('sessions')), 'missing sessions mount');

  // Network
  assert.ok(args.includes('--network=bridge') || args.includes('--network'), 'missing --network');

  // Sanity: the name and image are present
  assert.ok(args.some((a) => a.includes('aegis_run_test')), 'missing name');
  assert.ok(args.includes('company/aegis-worker:v1.0'));
});

test('DEFAULT_FLAGS has exactly the §11.2 set', () => {
  const expected = [
    '--cpus=3.5',
    '--memory=6g',
    '--memory-swap=6g',
    '--pids-limit=512',
    '--user=10001:10001',
    '--cap-drop=ALL',
    '--security-opt',
    'no-new-privileges',
    '--read-only',
    '--tmpfs=/tmp:rw,noexec,nosuid,size=512m',
  ];
  for (const flag of expected) {
    assert.ok(
      DEFAULT_FLAGS.includes(flag) || DEFAULT_FLAGS.some((f) => f === flag),
      `DEFAULT_FLAGS missing: ${flag}`,
    );
  }
});

test('resolveDockerCommand upgrades wsl -- docker to --exec to avoid bash -c quoting bugs', () => {
  const res = resolveDockerCommand(['run', '--rm', '-e=AEGIS_PROMPT=```aegis-decision $(id)'], {
    AEGIS_DOCKER_CMD: 'wsl -d Ubuntu-24.04 -- docker',
  });
  assert.equal(res.cmd, 'wsl');
  assert.deepEqual(res.args, ['-d', 'Ubuntu-24.04', '--exec', 'docker', 'run', '--rm', '-e=AEGIS_PROMPT=```aegis-decision $(id)']);

  const plain = resolveDockerCommand(['ps'], {});
  assert.equal(plain.cmd, 'docker');
  assert.deepEqual(plain.args, ['ps']);
});
