// node-daemon/executors/coding_agent.mjs — invoke a real coding agent CLI
// (Claude Code / Codex / AGY / QoderCLI) non-interactively and stream its
// output as envelope events.
//
// Session continuity (arch §15.3 resume + §3.1 session_id): consecutive
// prompts in the SAME session must CONTINUE the agent's native session, not
// start a fresh one — hence --resume / --continue / --conversation.
//
// The argv for every engine lives in engine_matrix.mjs, NOT in a switch here:
// that table is the single source of truth mirrored by
// docs/architecture/engine-provider-matrix.md and enforced by
// tests/integration/engine_matrix_test.mjs.

import { spawn } from 'node:child_process';
import { engineCommand } from './engine_matrix.mjs';

// Build the CLI args for an engine + optional sessionId. Delegates to the
// canonical matrix so code and docs cannot drift apart.
export function buildCodingAgentCommand(engine, prompt, sessionId, extra = {}) {
  // F17 §8.1: per-run model/reasoning selectors ride on the same matrix call;
  // without them the argv is unchanged.
  const { command, args } = engineCommand(engine, prompt, sessionId, {
    model: extra.model,
    reasoningLevel: extra.reasoningLevel,
  });
  // Tool-restriction argv (AO AllowedTools/DisallowedTools) appended AFTER the
  // engine's own flags, so a restricted profile's policy is what reaches the
  // CLI last - the fail-closed guarantee lives in tool_policy.mjs.
  if (extra.args && extra.args.length) args.push(...extra.args);
  return { command, args };
}

/**
 * Run a coding agent and feed its stdout/stderr to onEvent:
 *   {kind:'stdout', line}  for each output line
 *   {kind:'eof', code}     when the process exits
 *   {kind:'error', error}  on spawn error
 */
export function runCodingAgent(engine, prompt, onEvent, opts = {}) {
  let built;
  try {
    // F17 §8.1: selectors are per-run options, never process.env mutations.
    built = buildCodingAgentCommand(engine, prompt, opts.sessionId, {
      args: opts.toolArgs,
      model: opts.model,
      reasoningLevel: opts.reasoningLevel,
    });
  } catch (e) {
    onEvent({ kind: 'error', error: e.message });
    return null;
  }
  const { command, args } = built;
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
