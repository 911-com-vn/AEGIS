import { test } from 'node:test';
import assert from 'node:assert/strict';
import { spawn, spawnSync } from 'node:child_process';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { writeHooksFile } from '../../node-daemon/interceptors/hook.mjs';

const live = process.env.AEGIS_F7_LIVE === '1';
const hasClaude = spawnSync('which', ['claude'], { encoding: 'utf8' }).status === 0;

test('live claude hook probe', { skip: !live || !hasClaude, timeout: 60_000 }, async () => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'aegis-f7-'));
  const logPath = path.join(dir, 'hook.jsonl');
  const settingsPath = writeHooksFile(dir, { logPath });
  const child = spawn('claude', ['-p', 'ping', '--print', '--output-format', 'json', '--settings', settingsPath], {
    cwd: dir,
    env: { ...process.env, AEGIS_HOOK_LOG: logPath, AEGIS_DOSSIER: 'live-f7-probe' },
    stdio: ['ignore', 'pipe', 'pipe'],
  });
  let stdout = '';
  child.stdout.setEncoding('utf8');
  child.stdout.on('data', (d) => { stdout += d; });
  const code = await new Promise((resolve, reject) => {
    const t = setTimeout(() => { child.kill('SIGTERM'); reject(new Error('timeout')); }, 60_000);
    child.on('error', reject);
    child.on('close', (c) => { clearTimeout(t); resolve(c); });
  });
  assert.equal(code, 0);
  const log = fs.readFileSync(logPath, 'utf8');
  assert.ok(log.includes('"event":"UserPromptSubmit"'));
  assert.ok(log.includes('"event":"Stop"'));
  const submit = log.split('\n').map((l) => { try { return JSON.parse(l); } catch { return null; } }).find((o) => o?.event === 'UserPromptSubmit');
  assert.ok(submit.updatedPrompt.endsWith('</aegis-context>'));
  assert.equal(stdout.includes('<aegis-context>') && /"system"\s*:\s*"[^"]*<aegis-context>/.test(stdout), false);
});
