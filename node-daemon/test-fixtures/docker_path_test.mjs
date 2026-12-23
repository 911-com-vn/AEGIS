import { test } from 'node:test';
import assert from 'node:assert/strict';
import { dockerHostPath, dockerMountSpec, dockerMountList } from '../docker_path.mjs';
import { buildAgentRunArgs, buildWarmSandboxArgs } from '../container.mjs';

const win = { platform: 'win32' };

test('dockerHostPath translates Windows drive paths to WSL2 /mnt/<drive>', () => {
  assert.equal(dockerHostPath('C:\\AEGIS', win), '/mnt/c/AEGIS');
  assert.equal(dockerHostPath('d:/data/sessions/', win), '/mnt/d/data/sessions/');
  assert.equal(dockerHostPath('/mnt/c/AEGIS', win), '/mnt/c/AEGIS');
  assert.equal(dockerHostPath('/var/data/workspaces', win), '/var/data/workspaces');
  assert.equal(dockerHostPath('C:\\AEGIS', { platform: 'linux' }), 'C:\\AEGIS');
});

test('dockerMountSpec translates only the source side of a -v spec', () => {
  assert.equal(
    dockerMountSpec('C:\\Users\\Administrator\\.claude.json:/home/agent/.claude.json:ro', win),
    '/mnt/c/Users/Administrator/.claude.json:/home/agent/.claude.json:ro',
  );
  assert.equal(
    dockerMountSpec('/mnt/c/AEGIS:/app/workspaces:ro', win),
    '/mnt/c/AEGIS:/app/workspaces:ro',
  );
});

test('dockerMountList translates pipe-separated claude config mounts', () => {
  assert.equal(
    dockerMountList('C:\\Users\\Administrator\\.claude:/home/agent/.claude:ro|C:\\stage\\claude.json:/home/agent/.claude.json:ro', win),
    '/mnt/c/Users/Administrator/.claude:/home/agent/.claude:ro|/mnt/c/stage/claude.json:/home/agent/.claude.json:ro',
  );
});

test('buildAgentRunArgs and buildWarmSandboxArgs emit WSL mount sources on win32', () => {
  const orig = process.platform;
  Object.defineProperty(process, 'platform', { value: 'win32', configurable: true });
  try {
    const opts = {
      name: 'aegis-test',
      image: 'company/aegis-worker:v2.0',
      workspaceMount: 'C:\\AEGIS:/app/workspaces:ro',
      agentSessionsMount: 'C:\\tmp\\sessions:/home/agent/.sessions',
      claudeConfigMount: 'C:\\tmp\\stage\\claude.json:/home/agent/.claude.json:ro',
      env: { AEGIS_ENGINE: 'claude' },
    };
    for (const args of [buildAgentRunArgs(opts), buildWarmSandboxArgs(opts)]) {
      assert.ok(args.includes('-v=/mnt/c/AEGIS:/app/workspaces:ro'));
      assert.ok(args.includes('-v=/mnt/c/tmp/sessions:/home/agent/.sessions'));
      assert.ok(args.includes('-v=/mnt/c/tmp/stage/claude.json:/home/agent/.claude.json:ro'));
      assert.ok(!args.some((a) => a.includes('C:')));
    }
  } finally {
    Object.defineProperty(process, 'platform', { value: orig, configurable: true });
  }
});
