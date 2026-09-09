// node-daemon/executors/coding_agent.mjs — invoke a real coding agent CLI
// (Claude Code / Codex / AGY) non-interactively and stream its output as
// envelope events. The CLIs run on the HOST (the node daemon's machine),
// so we can connect to the agents already installed here without needing
// them inside the worker container.

import { spawn } from 'node:child_process';

// engine -> [binary, ...staticArgs]. The prompt is appended as the final arg.
const ENGINE_CMD = {
  claude: ['claude', '-p'],
  codex: ['codex', 'exec'],
  agy: ['agy', '-p'],
};

/**
 * Spawn a coding agent CLI for the given engine and prompt.
 * @param {string} engine - 'claude' | 'codex' | 'agy'
 * @param {string} prompt - the user's prompt
 * @returns {{spawnProcess: () => object, command:string}} */

export function buildCodingAgentCommand(engine, prompt) {
  const base = ENGINE_CMD[engine] || ENGINE_CMD.claude;
  return { command: base[0], args: [...base.slice(1), prompt] };
}

/**
 * Run a coding agent and feed its stdout/stderr to onEvent:
 *   {kind:'stdout', line}  for each output line
 *   {kind:'eof', code}     when the process exits
 *   {kind:'error', error}  on spawn error
 * @param {string} engine - 'claude' | 'codex' | 'agy'
 * @param {string} prompt - the user's prompt
 * @param {(e: object) => void} onEvent
 * @param {{cwd?:string, env?:object}} opts
 * @returns {object} child handle
 */
export function runCodingAgent(engine, prompt, onEvent, opts = {}) {
  const { command, args } = buildCodingAgentCommand(engine, prompt);
  let child;
  try {
    child = spawn(command, args, {
      cwd: opts.cwd || process.cwd(),
      env: { ...process.env, ...(opts.env || {}) },
      stdio: ['ignore', 'pipe', 'pipe'],
    });
  } catch (e) {
    onEvent({ kind: 'error', error: e.message });
    return null;
  }
  const read = (stream, tag) => {
    let buf = '';
    stream.on('data', (d) => {
      buf += d.toString('utf8');
      let nl;
      while ((nl = buf.indexOf('\n')) >= 0) {
        const line = buf.slice(0, nl); buf = buf.slice(nl + 1);
        if (line.trim()) onEvent({ kind: 'stdout', line, tag });
      }
    });
    stream.on('end', () => {
      if (buf.trim()) onEvent({ kind: 'stdout', line: buf, tag });
    });
  };
  read(child.stdout, 'out');
  read(child.stderr, 'err');
  child.on('exit', (code) => onEvent({ kind: 'eof', code: code ?? 0 }));
  child.on('error', (e) => onEvent({ kind: 'error', error: e.message }));
  return child;
}
