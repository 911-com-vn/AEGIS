// tests/integration/container_isolation_test.mjs — verify cgroups limits
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn } from 'node:child_process';

const IMAGE = process.env.AEGIS_WORKER_IMAGE || 'company/aegis-worker:v2.0';

function docker(args, opts = {}) {
  return new Promise((resolve, reject) => {
    const p = spawn('docker', args, { stdio: ['ignore', 'pipe', 'pipe'] });
    let stdout = '', stderr = '';
    p.stdout.on('data', (c) => stdout += c);
    p.stderr.on('data', (c) => stderr += c);
    p.on('close', (code) => resolve({ code, stdout, stderr }));
    p.on('error', reject);
  });
}

test('container respects --memory limit', async () => {
  // Run a small allocation that exceeds 256MB; if --memory is honored, OOM kills it
  const { code } = await docker([
    'run', '--rm', '--memory=256m', '--memory-swap=256m',
    IMAGE, 'node', '-e', 'const a=[];while(true)a.push(Buffer.alloc(1e7));',
  ]);
  // Exit 137 = SIGKILL (OOM), not 0 or 1
  assert.equal(code, 137, `expected OOM kill (137), got ${code}`);
});

test('container respects --cpus limit', { skip: 'cpus throttling is hard to assert deterministically' }, () => {});

test('container respects --pids-limit', async () => {
  // Fork-bomb attempt: bash fork() loop. With --pids-limit=20, container kills itself.
  const { code } = await docker([
    'run', '--rm', '--pids-limit=20', IMAGE,
    'sh', '-c', ':(){ :|:& };:',
  ]);
  // Either 137 (OOM / fork-kill) or non-zero; must NOT be 0
  assert.notEqual(code, 0, 'fork-bomb succeeded; --pids-limit ignored');
});
