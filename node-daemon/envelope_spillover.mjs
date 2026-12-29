// node-daemon/envelope_spillover.mjs — >64 KiB prompt envelope spillover
// (Paperclip Wave 1 adoption).
//
// Linux `MAX_ARG_STRLEN` (128 KiB) and Windows `CreateProcess` env/argv limits
// cause large prompts (e.g. long retry contexts, grounding dossiers, or review
// diffs) to fail with E2BIG when passed via `AEGIS_PROMPT`.
//
// When the encoded prompt exceeds `thresholdBytes` (default 64 KiB), the daemon
// writes a private JSON file (`0600`) inside the session directory and passes
// only `AEGIS_ENVELOPE_FILE`. The child (`agent-run.mjs`) reads and unlinks the
// file immediately before spawning the agent CLI; the daemon also unlinks it on
// teardown if startup fails before the child reads it.

import { randomBytes } from 'node:crypto';
import { mkdirSync, readFileSync, unlinkSync, writeFileSync } from 'node:fs';
import { join, posix } from 'node:path';

// 16 KiB stays safely below Windows CreateProcessW's 32,767-char command-line
// limit when passing `-e=AEGIS_PROMPT=...` to docker/wsl.exe.
export const DEFAULT_SPILLOVER_BYTES = 16_384; // 16 KiB

function safeUnlink(filePath) {
  if (!filePath) return;
  try {
    unlinkSync(filePath);
  } catch { /* already deleted by child or never created */ }
}

/**
 * Decide whether to pass `prompt` inline via `AEGIS_PROMPT` or spill it to a
 * private file referenced by `AEGIS_ENVELOPE_FILE`.
 *
 * @param {string} prompt
 * @param {{
 *   thresholdBytes?: number,
 *   hostDir: string,
 *   containerDir?: string,
 *   runId?: string,
 *   attempt?: number,
 * }} opts
 */
export function preparePromptEnvelope(prompt, opts = {}) {
  const text = String(prompt ?? '');
  const threshold = Number.isFinite(opts.thresholdBytes) && opts.thresholdBytes > 0
    ? opts.thresholdBytes
    : DEFAULT_SPILLOVER_BYTES;
  const bytes = Buffer.byteLength(text, 'utf8');

  if (bytes <= threshold || !opts.hostDir) {
    return {
      env: { AEGIS_PROMPT: text },
      spilled: false,
      bytes,
      hostPath: null,
      containerPath: null,
      cleanup() {},
    };
  }

  mkdirSync(opts.hostDir, { recursive: true });
  const safeRun = String(opts.runId || 'run').replace(/[^A-Za-z0-9._-]/g, '_').slice(0, 48);
  const attempt = Number.isFinite(opts.attempt) ? opts.attempt : 0;
  const rand = randomBytes(6).toString('hex');
  const filename = `env-${safeRun}-a${attempt}-${rand}.json`;
  const hostPath = join(opts.hostDir, filename);
  const containerPath = opts.containerDir
    ? posix.join(opts.containerDir, filename)
    : hostPath;

  const payload = JSON.stringify({ v: 1, prompt: text });
  writeFileSync(hostPath, payload, { encoding: 'utf8', mode: 0o600 });

  return {
    env: { AEGIS_ENVELOPE_FILE: containerPath },
    spilled: true,
    bytes,
    hostPath,
    containerPath,
    cleanup() {
      safeUnlink(hostPath);
    },
  };
}

/**
 * Consume the prompt inside the child process (`agent-run.mjs`).
 * When `AEGIS_ENVELOPE_FILE` is set, reads `{ prompt }`, deletes the file
 * immediately, and returns the prompt string. Otherwise returns `AEGIS_PROMPT`.
 */
export function consumePromptEnvelope(env = process.env) {
  const filePath = String(env?.AEGIS_ENVELOPE_FILE || '').trim();
  if (!filePath) {
    return String(env?.AEGIS_PROMPT || '');
  }
  try {
    const raw = readFileSync(filePath, 'utf8');
    const parsed = JSON.parse(raw);
    return typeof parsed?.prompt === 'string' ? parsed.prompt : '';
  } finally {
    safeUnlink(filePath);
  }
}
