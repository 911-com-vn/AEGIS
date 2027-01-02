// node-daemon/executors/setup_commands.mjs - a runner's setupCommands, run inside the
// agent container once per work item checkout.

import { spawn, spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { existsSync, writeFileSync } from 'node:fs';
import { writeFile } from 'node:fs/promises';
import { join } from 'node:path';

// The commands come from the factory definition and need none of the run's
// credentials.
const KEEP = /^(PATH|LANG|LC_[A-Z_]+|TERM|TMPDIR|HTTPS?_PROXY|NO_PROXY|https?_proxy|no_proxy)$/;

function cleanSetupEnv(env) {
  const clean = Object.fromEntries(Object.entries(env).filter(([k]) => KEEP.test(k)));
  clean.HOME = '/tmp';
  return clean;
}

/** SHA-256 (hex) of the canonical setup commands - the approvedSetupHash. Canonical
 *  form: the JSON array of the ordered command strings, verbatim. */
export function computeApprovedSetupHash(commands) {
  const canonical = JSON.stringify((Array.isArray(commands) ? commands : []).map((c) => String(c)));
  return createHash('sha256').update(canonical, 'utf8').digest('hex');
}

// TOCTOU pin: setup commands come from the repository, so a PR may change them after
// approval. A supplied pin must match, checked BEFORE anything runs; no pin = as before.
function approvedSetupHashError(commands, expected) {
  if (expected === undefined || expected === null || expected === '') return '';
  const want = String(expected).trim().toLowerCase();
  const got = computeApprovedSetupHash(commands);
  if (!/^[0-9a-f]{64}$/.test(want) || want !== got) {
    return `setup commands rejected: approvedSetupHash mismatch (expected ${want.slice(0, 12)}..., computed ${got.slice(0, 12)}...) - no setup command was run`;
  }
  return '';
}

/** @returns {string} '' on success, else what failed. */
export function runSetupCommands(commands, cwd, {
  env = process.env, timeoutMs = 600_000, wrap = (command, args) => ({ command, args }), expectedApprovedSetupHash,
} = {}) {
  const hashError = approvedSetupHashError(commands, expectedApprovedSetupHash);
  if (hashError) return hashError;
  if (!Array.isArray(commands) || commands.length === 0) return '';
  // Without a clone there is nowhere to remember it ran, and the directory is
  // shared by other work items.
  const gitDir = join(cwd, '.git');
  if (!existsSync(gitDir)) return '';
  const marker = join(gitDir, 'aegis-setup-done');
  if (existsSync(marker)) return '';
  const clean = cleanSetupEnv(env);
  for (const command of commands) {
    // Output goes to stderr so it is never read as the agent's reply.
    const sh = wrap('sh', ['-c', String(command)]);
    const r = spawnSync(sh.command, sh.args, { cwd, env: clean, stdio: ['ignore', 2, 2], timeout: timeoutMs });
    if (r.status !== 0) return `setup command failed (${r.status ?? r.signal}): ${command}`;
  }
  writeFileSync(marker, '');
  return '';
}

function runOneCommandAsync(cmd, args, { cwd, env, timeoutMs }) {
  return new Promise((resolve) => {
    let settled = false;
    let timedOut = false;
    const child = spawn(cmd, args, { cwd, env, stdio: ['ignore', 2, 2], windowsHide: true });
    const timer = timeoutMs > 0
      ? setTimeout(() => {
        timedOut = true;
        try { child.kill('SIGTERM'); } catch { /* already gone */ }
      }, timeoutMs)
      : null;
    const finish = (res) => {
      if (settled) return;
      settled = true;
      if (timer) clearTimeout(timer);
      resolve(res);
    };
    child.on('error', () => finish({ status: null, signal: null }));
    child.on('close', (code, signal) => finish({
      status: timedOut ? null : code,
      signal: signal ?? (timedOut ? 'SIGTERM' : null),
    }));
  });
}

/**
 * Non-blocking counterpart to runSetupCommands() so long-running setup scripts
 * do not stall the event loop.
 * @returns {Promise<string>} '' on success, else what failed.
 */
export async function runSetupCommandsAsync(commands, cwd, {
  env = process.env, timeoutMs = 600_000, wrap = (command, args) => ({ command, args }), expectedApprovedSetupHash,
} = {}) {
  const hashError = approvedSetupHashError(commands, expectedApprovedSetupHash);
  if (hashError) return hashError;
  if (!Array.isArray(commands) || commands.length === 0) return '';
  const gitDir = join(cwd, '.git');
  if (!existsSync(gitDir)) return '';
  const marker = join(gitDir, 'aegis-setup-done');
  if (existsSync(marker)) return '';
  const clean = cleanSetupEnv(env);
  for (const command of commands) {
    const sh = wrap('sh', ['-c', String(command)]);
    const r = await runOneCommandAsync(sh.command, sh.args, { cwd, env: clean, timeoutMs });
    if (r.status !== 0) return `setup command failed (${r.status ?? r.signal}): ${command}`;
  }
  await writeFile(marker, '');
  return '';
}
