// node-daemon/executors/coding_agent.mjs — invoke a real coding agent CLI
// (Claude Code / Codex / AGY / QoderCLI) non-interactively and stream its output as
// envelope events. The CLIs run on the HOST (the node daemon's machine).
//
// Session continuity (arch §15.3 resume + §3.1 session_id): consecutive
// prompts in the SAME session must CONTINUE the agent's native session, not
// start a fresh one. We use ---resume / ---continue / ---conversation.

import { spawn } from 'node:child_process';

// Build the CLI args for an engine + optional sessionId.
//   claude: claude -p (--resume <id> | --continue) <prompt>
//   codex:  codex exec (resume <id> | --continue) <prompt>
//   agy:    agy (--conversation <id> | --continue) -p <prompt>
//   qodercli: qodercli -p (--resume <id> | --continue) <prompt>
export function buildCodingAgentCommand(engine, prompt, sessionId) {
  switch (engine) {
    case 'claude':
      return {
        command: 'claude',
        args: sessionId
          ? ['-p', '--resume', sessionId, prompt]
          : ['-p', '--continue', prompt],
      };
    case 'codex':
      return {
        command: 'codex',
        args: sessionId
          ? ['exec', 'resume', sessionId, prompt]
          : ['exec', 'resume', '--last', prompt],
      };
    case 'agy':
      return {
        command: 'agy',
        args: sessionId
          ? ['--conversation', sessionId, '-p', prompt]
          : ['--continue', '-p', prompt],
      };
    case 'qodercli':
      return {
        command: 'qodercli',
        args: sessionId
          ? ['-p', '--resume', sessionId, prompt]
          : ['-p', '--continue', prompt],
      };
    default:
      return { command: 'claude', args: ['-p', '--continue', prompt] };
  }
}

/**
 * Run a coding agent and feed its stdout/stderr to onEvent:
 *   {kind:'stdout', line}  for each output line
 *   {kind:'eof', code}     when the process exits
 *   {kind:'error', error}  on spawn error
 */
export function runCodingAgent(engine, prompt, onEvent, opts = {}) {
  const { command, args } = buildCodingAgentCommand(engine, prompt, opts.sessionId);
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
