// tests/integration/readonly_filesystem_test.mjs — verify --read-only honored
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';

const IMAGE = process.env.AEGIS_WORKER_IMAGE || 'company/aegis-worker:v2.0';

function docker(args) {
  return new Promise((resolve, reject) => {
    const p = spawn('docker', args, { stdio: ['ignore', 'pipe', 'pipe'] });
    let stdout = '', stderr = '';
    p.stdout.on('data', (c) => stdout += c);
    p.stderr.on('data', (c) => stderr += c);
    p.on('close', (code) => resolve({ code, stdout, stderr }));
    p.on('error', reject);
  });
}

test('writing to /usr fails when --read-only', async () => {
  const { code, stderr } = await docker([
    'run', '--rm', '--read-only', '--tmpfs=/tmp:rw,noexec,nosuid,size=512m',
    IMAGE, 'touch', '/usr/x',
  ]);
  assert.notEqual(code, 0, 'write to /usr succeeded; --read-only ignored');
  assert.match(stderr, /Read-only|read-only|touch/i);
});

test('writing to /tmp succeeds via tmpfs', async () => {
  const { code, stdout } = await docker([
    'run', '--rm', '--read-only', '--tmpfs=/tmp:rw,noexec,nosuid,size=512m',
    IMAGE, 'sh', '-c', 'touch /tmp/x && echo ok',
  ]);
  assert.equal(code, 0);
  assert.match(stdout, /ok/);
});
