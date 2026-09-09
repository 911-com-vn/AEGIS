#!/usr/bin/env node
// node-daemon/agent-run.mjs — in-container entry point that runs the
// coding agent with §15.3 session resume. The daemon spawns the worker
// container with AEGIS_ENGINE / AEGIS_PROMPT / AEGIS_SESSION_ID env; this
// script invokes the matching CLI and inherits stdout/stderr so the
// daemon's wrapper captures it as envelope events.

import { spawn } from 'node:child_process';
import { buildCodingAgentCommand } from './executors/coding_agent.mjs';

const engine = process.env.AEGIS_ENGINE || 'claude';
const prompt = process.env.AEGIS_PROMPT || '';
const sessionId = process.env.AEGIS_SESSION_ID || '';

const { command, args } = buildCodingAgentCommand(engine, prompt, sessionId);
console.error(`[agent-run] engine=${engine} session=${sessionId || '(new)'} cmd=${command}`);

const child = spawn(command, args, {
  stdio: ['ignore', 'inherit', 'inherit'],
  env: process.env,
});
child.on('exit', (code) => process.exit(code ?? 0));
child.on('error', (e) => {
  console.error('[agent-run] spawn error:', e.message);
  process.exit(1);
});
