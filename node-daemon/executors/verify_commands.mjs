// node-daemon/executors/verify_commands.mjs — Trusted post-run harness
// verification for F16-Δ11 / F17-Δ30:
//   - Executes declared verifyCommands outside the agent process with a clean,
//     credential-free environment.
//   - Measures git diff insertions (max_added_lines) and deletions across
//     tracked + untracked files using SAFE_GIT (hooks/fsmonitor disabled).
//   - Enforces forbidden_paths glob rules against all changed/created files.
//   - Produces a structured harness_verify object sent over the daemon's
//     control-plane NATS envelope (never parsed from agent stdout).

import { spawnSync } from 'node:child_process';
import { existsSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';

const SAFE_ENV_KEEP = /^(PATH|LANG|LC_[A-Z_]+|TERM|TMPDIR|SYSTEMROOT|COMSPEC|PATHEXT)$/i;
const SAFE_GIT = ['-c', 'core.hooksPath=/dev/null', '-c', 'core.fsmonitor=false'];
const COMMIT_RE = /^[0-9a-f]{7,40}$/i;
const MAX_OUTPUT_TAIL_BYTES = 4096;
const DEFAULT_TIMEOUT_SEC = 300;
const MIN_TIMEOUT_SEC = 10;
const MAX_TIMEOUT_SEC = 1800;

/**
 * Strip every credential/secret env var before running harness verification.
 * @param {Record<string, string|undefined>} env
 * @returns {Record<string, string>}
 */
export function buildCleanVerifyEnv(env = process.env) {
  const clean = {};
  for (const [k, v] of Object.entries(env || {})) {
    if (v === undefined) continue;
    if (SAFE_ENV_KEEP.test(k)) clean[k] = String(v);
  }
  clean.HOME = '/tmp';
  return clean;
}

/**
 * Convert a safe repository-relative glob pattern into a RegExp.
 * Supports ** (any nested path segments), * (single segment), and ?.
 * Rejects patterns containing ".." or leading slashes.
 * @param {string} pattern
 * @returns {RegExp|null}
 */
export function globToRegExp(pattern) {
  const raw = String(pattern ?? '').trim().replace(/\\/g, '/');
  if (!raw || raw.startsWith('/') || raw.split('/').includes('..')) return null;
  let re = '^';
  for (let i = 0; i < raw.length; i += 1) {
    const ch = raw[i];
    if (ch === '*') {
      if (raw[i + 1] === '*') {
        if (raw[i + 2] === '/') {
          re += '(?:.*/)?';
          i += 2;
        } else {
          re += '.*';
          i += 1;
        }
      } else {
        re += '[^/]*';
      }
    } else if (ch === '?') {
      re += '[^/]';
    } else if (/[.+^${}()|[\]\\]/.test(ch)) {
      re += '\\' + ch;
    } else {
      re += ch;
    }
  }
  re += '$';
  return new RegExp(re);
}

/**
 * Return sorted unique changed files matching any forbidden glob pattern.
 * @param {string[]} changedFiles
 * @param {string[]} patterns
 * @returns {string[]}
 */
export function matchForbiddenPaths(changedFiles, patterns) {
  if (!Array.isArray(changedFiles) || !Array.isArray(patterns) || patterns.length === 0) {
    return [];
  }
  const compiled = patterns.map(globToRegExp).filter(Boolean);
  if (compiled.length === 0) return [];
  const hits = new Set();
  for (const file of changedFiles) {
    const norm = String(file ?? '').trim().replace(/\\/g, '/').replace(/^\.\//, '');
    if (!norm) continue;
    if (compiled.some((re) => re.test(norm))) {
      hits.add(norm);
    }
  }
  return Array.from(hits).sort();
}

/**
 * Parse `git diff --numstat` output into insertions, deletions, and files.
 * Binary rows ("-\t-\tpath") record the path without throwing on NaN.
 * @param {string} stdout
 * @returns {{diffAdded: number, diffDeleted: number, files: string[]}}
 */
export function parseNumstat(stdout) {
  let diffAdded = 0;
  let diffDeleted = 0;
  const files = [];
  for (const line of String(stdout ?? '').split(/\r?\n/)) {
    if (!line.trim()) continue;
    const parts = line.split('\t');
    if (parts.length < 3) continue;
    const added = Number.parseInt(parts[0], 10);
    const deleted = Number.parseInt(parts[1], 10);
    if (Number.isFinite(added) && added > 0) diffAdded += added;
    if (Number.isFinite(deleted) && deleted > 0) diffDeleted += deleted;
    const path = parts.slice(2).join('\t').trim();
    if (path) files.push(path);
  }
  return { diffAdded, diffDeleted, files };
}

function countTextLines(filePath) {
  try {
    const st = statSync(filePath);
    if (!st.isFile() || st.size === 0 || st.size > 4 * 1024 * 1024) return 0;
    const buf = readFileSync(filePath);
    // Treat files containing NUL byte in the first 8KB as binary.
    const probe = buf.subarray(0, Math.min(buf.length, 8192));
    if (probe.includes(0)) return 0;
    let lines = 0;
    for (let i = 0; i < buf.length; i += 1) {
      if (buf[i] === 0x0a) lines += 1;
    }
    if (buf[buf.length - 1] !== 0x0a) lines += 1;
    return lines;
  } catch {
    return 0;
  }
}

/**
 * Collect git diff insertions/deletions and all changed + untracked files.
 * @param {string} cwd
 * @param {{baseRef?: string, runSync?: typeof spawnSync, env?: Record<string, string>}} [opts]
 */
export function collectGitDiffStats(cwd, opts = {}) {
  const run = opts.runSync || spawnSync;
  const cleanEnv = opts.env || buildCleanVerifyEnv();
  if (!cwd || !existsSync(join(cwd, '.git'))) {
    return { diffAdded: 0, diffDeleted: 0, files: [], gitAvailable: false };
  }
  const ref = opts.baseRef && COMMIT_RE.test(String(opts.baseRef)) ? String(opts.baseRef) : 'HEAD';
  const diffRes = run('git', [...SAFE_GIT, 'diff', '--numstat', ref], {
    cwd,
    env: cleanEnv,
    encoding: 'utf8',
    timeout: 60_000,
    windowsHide: true,
  });
  const parsed = parseNumstat(diffRes?.stdout || '');
  const fileSet = new Set(parsed.files);
  let diffAdded = parsed.diffAdded;
  const diffDeleted = parsed.diffDeleted;

  const untrackedRes = run('git', [...SAFE_GIT, 'ls-files', '--others', '--exclude-standard'], {
    cwd,
    env: cleanEnv,
    encoding: 'utf8',
    timeout: 30_000,
    windowsHide: true,
  });
  for (const rel of String(untrackedRes?.stdout || '').split(/\r?\n/)) {
    const trimmed = rel.trim();
    if (!trimmed) continue;
    fileSet.add(trimmed);
    diffAdded += countTextLines(join(cwd, trimmed));
  }
  return {
    diffAdded,
    diffDeleted,
    files: Array.from(fileSet).sort(),
    gitAvailable: true,
  };
}

function clampTimeoutMs(timeoutSec) {
  const n = Number(timeoutSec);
  const sec = Number.isFinite(n) && n > 0
    ? Math.max(MIN_TIMEOUT_SEC, Math.min(MAX_TIMEOUT_SEC, Math.trunc(n)))
    : DEFAULT_TIMEOUT_SEC;
  return sec * 1000;
}

function tailBytes(text, maxBytes = MAX_OUTPUT_TAIL_BYTES) {
  const buf = Buffer.from(String(text ?? ''), 'utf8');
  if (buf.length <= maxBytes) return buf.toString('utf8');
  return buf.subarray(buf.length - maxBytes).toString('utf8');
}

function execShellCommand(command, { cwd, env, timeoutMs, runSync, platform }) {
  const r = runSync('sh', ['-c', command], {
    cwd,
    env,
    encoding: 'utf8',
    timeout: timeoutMs,
    windowsHide: true,
  });
  if (r?.error?.code === 'ENOENT' && (platform || process.platform) === 'win32') {
    return runSync(command, {
      cwd,
      env,
      encoding: 'utf8',
      timeout: timeoutMs,
      windowsHide: true,
      shell: true,
    });
  }
  return r;
}

/**
 * Execute trusted post-run harness verification.
 * @param {{
 *   cwd: string,
 *   verifySpec: {
 *     commands?: string[],
 *     timeout_sec?: number,
 *     max_added_lines?: number,
 *     forbidden_paths?: string[],
 *     base_ref?: string,
 *   },
 *   env?: Record<string, string|undefined>,
 *   runSync?: typeof spawnSync,
 *   platform?: string,
 * }} opts
 */
export function runHarnessVerify({ cwd, verifySpec, env = process.env, runSync = spawnSync, platform = process.platform }) {
  if (!verifySpec || typeof verifySpec !== 'object') return null;
  const commands = Array.isArray(verifySpec.commands) ? verifySpec.commands.map((c) => String(c || '').trim()).filter(Boolean) : [];
  const maxAddedLines = Number.isFinite(Number(verifySpec.max_added_lines)) && Number(verifySpec.max_added_lines) > 0
    ? Math.trunc(Number(verifySpec.max_added_lines))
    : 0;
  const forbiddenPaths = Array.isArray(verifySpec.forbidden_paths)
    ? verifySpec.forbidden_paths.map((p) => String(p || '').trim()).filter(Boolean)
    : [];
  if (commands.length === 0 && maxAddedLines <= 0 && forbiddenPaths.length === 0) {
    return null;
  }

  const cleanEnv = buildCleanVerifyEnv(env);
  const startedAt = Date.now();
  const diff = collectGitDiffStats(cwd, { baseRef: verifySpec.base_ref, runSync, env: cleanEnv });
  const forbiddenTouched = matchForbiddenPaths(diff.files, forbiddenPaths);
  const forbiddenOk = forbiddenTouched.length === 0;
  const diffOk = maxAddedLines <= 0 || diff.diffAdded <= maxAddedLines;

  let exitCode = 0;
  const outputChunks = [];
  const deadline = startedAt + clampTimeoutMs(verifySpec.timeout_sec);

  for (const cmd of commands) {
    const remainingMs = deadline - Date.now();
    if (remainingMs <= 0) {
      exitCode = 124;
      outputChunks.push(`verify timeout exceeded before: ${cmd}`);
      break;
    }
    const r = execShellCommand(cmd, { cwd, env: cleanEnv, timeoutMs: remainingMs, runSync, platform });
    const combined = `${r?.stdout || ''}${r?.stderr || ''}`.trim();
    if (r?.error) {
      exitCode = r.error.code === 'ETIMEDOUT' ? 124 : 1;
      outputChunks.push(`$ ${cmd}\n${combined || r.error.message}`);
      break;
    }
    if (typeof r?.status === 'number' && r.status !== 0) {
      exitCode = r.status;
      outputChunks.push(`$ ${cmd}\n${combined}`);
      break;
    }
    if (r?.status === null) {
      exitCode = r?.signal ? 128 : 1;
      outputChunks.push(`$ ${cmd}\nterminated by signal ${r?.signal || 'unknown'}\n${combined}`);
      break;
    }
  }

  const runtimeMs = Math.max(0, Date.now() - startedAt);
  const passed = exitCode === 0 && diffOk && forbiddenOk;
  return {
    exit_code: exitCode,
    runtime_ms: runtimeMs,
    diff_added: diff.diffAdded,
    diff_deleted: diff.diffDeleted,
    max_added_lines: maxAddedLines,
    diff_ok: diffOk,
    forbidden_touched: forbiddenTouched,
    forbidden_ok: forbiddenOk,
    passed,
    output_tail: passed ? '' : tailBytes(outputChunks.join('\n---\n')),
  };
}
