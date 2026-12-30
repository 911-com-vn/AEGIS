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

import { constants } from 'node:os';
import { spawn, spawnSync } from 'node:child_process';
import { engineCommand } from './engine_matrix.mjs';
import { killProcessGroup } from './acp_flavors.mjs';
import { buildEscalatingStopSteps, buildGroupKillTargets } from '../arch_p0_wave_k.mjs';
import { createBoundedOutputDrain } from '../concurrency_wave_h.mjs';

// Build the CLI args for an engine + optional sessionId. Delegates to the
// canonical matrix so code and docs cannot drift apart.
export function buildCodingAgentCommand(engine, prompt, sessionId, extra = {}) {
  // F17 §8.1: per-run model/reasoning selectors ride on the same matrix call;
  // without them the argv is unchanged.
  const { command, args } = engineCommand(engine, prompt, sessionId, {
    model: extra.model,
    reasoningLevel: extra.reasoningLevel,
    newSession: extra.newSession,
  });
  // Codex CLI accepts `--sandbox <mode>` only on `codex exec` (not on
  // `codex exec resume`), and before the prompt positional argument.
  // Keep `engine_matrix.mjs` untouched so the doc mirror contract stays intact.
  if (engine === 'codex' && extra.args && extra.args.length && extra.args.includes('--sandbox') && args[0] === 'exec') {
    const rest = args.slice(1).filter((a) => a !== 'resume' && a !== '--last');
    if (sessionId) {
      const sidIdx = rest.indexOf(sessionId);
      if (sidIdx >= 0) rest.splice(sidIdx, 1);
    }
    return { command, args: ['exec', ...extra.args, ...rest] };
  }
  // Tool-restriction argv (AO AllowedTools/DisallowedTools) appended AFTER the
  // engine's own flags, so a restricted profile's policy is what reaches the
  // CLI last - the fail-closed guarantee lives in tool_policy.mjs.
  if (extra.args && extra.args.length) args.push(...extra.args);
  return { command, args };
}

/**
 * Stop a spawned coding-agent process using escalating stop steps and
 * cross-platform process-group kill targets (Windows taskkill /T /F or POSIX -pid).
 */
export function stopCodingAgentProcess(child, { graceMs = 2_000, platform = process.platform, runSync = spawnSync } = {}) {
  if (!child || child.exitCode !== null) return;
  const steps = buildEscalatingStopSteps(graceMs);
  if (platform === 'win32' && Number.isInteger(child.pid) && child.pid > 0) {
    const targets = buildGroupKillTargets(child.pid, platform);
    for (const t of targets) {
      if (t.cmd) {
        try { runSync(t.cmd, t.args, { stdio: 'ignore', windowsHide: true }); } catch {}
      }
    }
    try { child.kill(); } catch {}
    return;
  }
  killProcessGroup(child, steps[0]?.waitMs ?? graceMs);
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
      newSession: opts.newSession,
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
      detached: process.platform !== 'win32',
      windowsHide: true,
    });
  } catch (e) {
    onEvent({ kind: 'error', error: e.message });
    return null;
  }
  const errDrain = createBoundedOutputDrain(64 * 1024);
  const read = (stream, tag) => {
    let buf = '';
    stream.on('data', (d) => {
      if (tag === 'err') errDrain.push(d);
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
  child.on('exit', (code, signal) => {
    // Killed: no exit code, and not a success.
    const exitCode = code ?? 128 + (constants.signals[signal] ?? 0);
    const stderrTail = errDrain.text().trim();
    onEvent({ kind: 'eof', code: exitCode, ...(exitCode !== 0 && stderrTail ? { stderrTail } : {}) });
  });
  child.on('error', (e) => onEvent({ kind: 'error', error: e.message }));
  // To the whole group, as a terminal's Ctrl-C does: the CLI may be a wrapper.
  child.interrupt = () => {
    if (child.exitCode !== null || child.signalCode !== null) return false;
    if (process.platform === 'win32') return child.kill('SIGINT');
    try { return process.kill(-child.pid, 'SIGINT'); } catch { return false; }
  };
  child.stop = () => stopCodingAgentProcess(child, { graceMs: opts.stopGraceMs ?? 2_000 });
  return child;
}
