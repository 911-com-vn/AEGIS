#!/usr/bin/env node
// node-daemon/agent-run.mjs — in-container entry point that runs the
// coding agent with §15.3 session resume. The daemon spawns the worker
// container with AEGIS_ENGINE / AEGIS_PROMPT / AEGIS_SESSION_ID env; this
// script invokes the matching CLI and inherits stdout/stderr so the
// daemon's wrapper captures it as envelope events.
//
// Working directory: the agent MUST run in the mounted workspace, not in the
// image's own WORKDIR. `/app` holds this daemon's source (the Dockerfile
// copies node-daemon/ there at build time), so an agent started there would
// inspect AEGIS itself instead of the user's repository. The daemon passes
// AEGIS_WORKDIR (default /app/workspaces, the workspace bind mount).

import { spawn } from 'node:child_process';
import { existsSync, statSync } from 'node:fs';
import { buildCodingAgentCommand } from './executors/coding_agent.mjs';

const engine = process.env.AEGIS_ENGINE || 'claude';
const prompt = process.env.AEGIS_PROMPT || '';
const sessionId = process.env.AEGIS_SESSION_ID || '';

/**
 * Resolve the directory the agent runs in: the mounted workspace when it is
 * present, otherwise the image WORKDIR so a missing mount degrades to the old
 * behaviour instead of failing.
 */
export function resolveWorkdir(env = process.env) {
  const candidates = [env.AEGIS_WORKDIR, '/app/workspaces'].filter(Boolean);
  for (const dir of candidates) {
    try {
      if (existsSync(dir) && statSync(dir).isDirectory()) return dir;
    } catch { /* fall through */ }
  }
  return process.env.AEGIS_WORKDIR || '/app';
}

const workdir = resolveWorkdir();
const { command, args } = buildCodingAgentCommand(engine, prompt, sessionId);
console.error(`[agent-run] engine=${engine} session=${sessionId || '(new)'} cwd=${workdir} cmd=${command}`);

const child = spawn(command, args, {
  stdio: ['ignore', 'inherit', 'inherit'],
  env: process.env,
  cwd: workdir,
});
child.on('exit', (code) => process.exit(code ?? 0));
child.on('error', (e) => {
  console.error('[agent-run] spawn error:', e.message);
  process.exit(1);
});
