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
import { constants } from 'node:os';
import { existsSync, statSync } from 'node:fs';
import { buildCodingAgentCommand } from './executors/coding_agent.mjs';
import { runSetupCommandsAsync } from './executors/setup_commands.mjs';
import { consumePromptEnvelope } from './envelope_spillover.mjs';
import { sandboxed, exitStatus } from './agent_sandbox.mjs';

const engine = process.env.AEGIS_ENGINE || 'claude';
const prompt = consumePromptEnvelope(process.env);
const sessionId = process.env.AEGIS_SESSION_ID || '';
// F17 §8.1: per-run selectors forwarded by the daemon (not secrets; empty when
// unset so the engine's default argv is unchanged).
const model = process.env.AEGIS_MODEL || '';
const reasoningLevel = process.env.AEGIS_REASONING_LEVEL || '';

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
// AEGIS_TOOL_ARGS carries the restricted-profile policy (AllowedTools /
// DisallowedTools) from the daemon into the container. Not JSON? Then treat as
// absent - but the daemon already fail-closed before reaching here if the
// policy was unsupported, so a malformed value is a daemon bug we surface.
let toolArgs = [];
try {
  toolArgs = process.env.AEGIS_TOOL_ARGS ? JSON.parse(process.env.AEGIS_TOOL_ARGS) : [];
} catch {
  toolArgs = [];
}
const { command, args } = buildCodingAgentCommand(engine, prompt, sessionId, {
  args: toolArgs,
  model,
  reasoningLevel,
});
console.error(`[agent-run] engine=${engine} session=${sessionId || '(new)'} cwd=${workdir} cmd=${command}${model ? ' model=' + model : ''}${reasoningLevel ? ' effort=' + reasoningLevel : ''}${toolArgs.length ? ' tools=' + JSON.stringify(toolArgs) : ''}`);

let setup = [];
try {
  setup = process.env.AEGIS_SETUP_COMMANDS ? JSON.parse(process.env.AEGIS_SETUP_COMMANDS) : [];
} catch {
  setup = [];
}
// Setup commands come from the repository, so they are confined like the agent.
const wrap = (cmd, argv) => sandboxed(cmd, argv, workdir, process.env);
const setupError = await runSetupCommandsAsync(setup, workdir, { wrap });
if (setupError) {
  console.error(`[agent-run] ${setupError}`);
  process.exit(1);
}

const cli = wrap(command, args);
const child = spawn(cli.command, cli.args, {
  stdio: ['ignore', 'inherit', 'inherit'],
  env: process.env,
  cwd: workdir,
});
// An agent that was killed has no exit code. Report it as a shell does: 0 would
// turn a run that ran out of memory into a success.
child.on('exit', (code, signal) => process.exit(exitStatus(code ?? 128 + (constants.signals[signal] ?? 0), process.env)));
child.on('error', (e) => {
  console.error('[agent-run] spawn error:', e.message);
  process.exit(1);
});
