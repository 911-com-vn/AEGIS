// node-daemon/agent_sandbox.mjs - Landlock inside the worker container.
//
// The container is the isolation boundary. It still has to mount the node's
// whole sessions volume, which holds the daemon's log, leases and other runs'
// files. With AEGIS_AGENT_LANDLOCK=1 the job is started under aegis-runner and
// gets everything the container offers except that volume, of which it keeps
// only its own hook feed.

import { existsSync, readdirSync, writeFileSync } from 'node:fs';
import { join } from 'node:path';

export const SANDBOX_ENV = 'AEGIS_AGENT_LANDLOCK';
const HOME = '/home/agent';
const SESSIONS = '.sessions';

/**
 * The exit status to report for a job. aegis-runner exits 125 when it cannot
 * confine the job, which to the daemon means "docker run failed", a reason to
 * try again. It is a fault of the setup (78, EX_CONFIG).
 */
export function exitStatus(code, env) {
  return code === 125 && env?.[SANDBOX_ENV] === '1' ? 78 : code;
}

/**
 * @param {string} command
 * @param {string[]} args
 * @param {string} workdir
 * @param {Record<string, string|undefined>} env
 * @returns {{command: string, args: string[]}} the command to start instead
 */
export function sandboxed(command, args, workdir, env, { home = HOME } = {}) {
  if (env?.[SANDBOX_ENV] !== '1') return { command, args };
  // /tmp is the runner's primary directory; -inherit-env keeps the real HOME.
  // stdio mode passes the agent's output through as it is.
  const flags = ['-landlock', '-inherit-env', '-mode', 'stdio', '-home', '/tmp', '-cwd', workdir];
  const grant = (flag, path) => { if (existsSync(path)) flags.push(flag, path); };
  for (const p of ['/var/tmp', '/dev/shm']) grant('-scratch', p);
  // The daemon's own code and tools, and the Go toolchain of the dev image.
  for (const p of ['/app', '/opt', '/sys']) grant('-ro', p);
  for (const entry of readdirSync(home, { withFileTypes: true })) {
    if (entry.name === SESSIONS) continue;
    flags.push(entry.isDirectory() ? '-ro' : '-ro-file', join(home, entry.name));
  }
  const hooks = env.AEGIS_HOOK_EVENTS;
  if (hooks) {
    // A rule names an existing file.
    writeFileSync(hooks, '', { flag: 'a' });
    flags.push('-rw-file', hooks);
  }
  return { command: 'aegis-runner', args: [...flags, '--', command, ...args] };
}
