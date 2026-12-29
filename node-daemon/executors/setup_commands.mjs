// node-daemon/executors/setup_commands.mjs - a runner's setupCommands, run inside the
// agent container once per work item checkout.

import { spawnSync } from 'node:child_process';
import { existsSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

// The commands come from the factory definition and need none of the run's
// credentials.
const KEEP = /^(PATH|LANG|LC_[A-Z_]+|TERM|TMPDIR|HTTPS?_PROXY|NO_PROXY|https?_proxy|no_proxy)$/;

/** @returns {string} '' on success, else what failed. */
export function runSetupCommands(commands, cwd, {
  env = process.env, timeoutMs = 600_000, wrap = (command, args) => ({ command, args }),
} = {}) {
  if (!Array.isArray(commands) || commands.length === 0) return '';
  // Without a clone there is nowhere to remember it ran, and the directory is
  // shared by other work items.
  const gitDir = join(cwd, '.git');
  if (!existsSync(gitDir)) return '';
  const marker = join(gitDir, 'aegis-setup-done');
  if (existsSync(marker)) return '';
  const clean = Object.fromEntries(Object.entries(env).filter(([k]) => KEEP.test(k)));
  clean.HOME = '/tmp';
  for (const command of commands) {
    // Output goes to stderr so it is never read as the agent's reply.
    const sh = wrap('sh', ['-c', String(command)]);
    const r = spawnSync(sh.command, sh.args, { cwd, env: clean, stdio: ['ignore', 2, 2], timeout: timeoutMs });
    if (r.status !== 0) return `setup command failed (${r.status ?? r.signal}): ${command}`;
  }
  writeFileSync(marker, '');
  return '';
}
