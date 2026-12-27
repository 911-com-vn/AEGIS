// tests/integration/no_root_user_test.mjs — verify container runs as UID 10001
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

test('container runs as non-root user', async () => {
  const { stdout, code } = await docker(['run', '--rm', IMAGE, 'whoami']);
  assert.equal(code, 0);
  assert.equal(stdout.trim(), 'agent', `expected 'agent', got '${stdout.trim()}'`);
});

test('container uid is 10001', async () => {
  const { stdout, code } = await docker(['run', '--rm', IMAGE, 'id', '-u']);
  assert.equal(code, 0);
  assert.equal(stdout.trim(), '10001', `expected uid 10001, got '${stdout.trim()}'`);
});
