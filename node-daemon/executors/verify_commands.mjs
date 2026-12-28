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
import { copyFileSync, existsSync, lstatSync, mkdirSync, mkdtempSync, readFileSync, realpathSync, rmSync, statSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join, sep } from 'node:path';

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

const TEST_FILE_RE = /(?:^|\/)(?:tests?|test-fixtures)\/|(_test\.go|\.(?:test|spec)\.[cm]?[jt]sx?|_test\.py)$/i;
const SAFE_GIT_REF_RE = /^[A-Za-z0-9][A-Za-z0-9._/@~^-]{0,127}$/;

function isSafeGitRef(ref) {
  const s = String(ref || '').trim();
  return Boolean(s && !s.includes('..') && SAFE_GIT_REF_RE.test(s));
}

/**
 * Execute Red-Before / Green-After verification on a detached worktree at baseRef.
 * Proves that newly added/modified tests FAIL on the old code before PASSING on HEAD.
 */
export function runRedBeforeGreenAfter({
  cwd,
  testCmd,
  testFiles = [],
  baseRef = 'origin/main',
  env,
  timeoutMs = 120_000,
  runSync = spawnSync,
  platform = process.platform,
}) {
  const result = {
    proof_mode: 'red_green',
    base_sha: '',
    test_files_checked: [],
    before_exit_code: -1,
    after_exit_code: -1,
    red_before_ok: false,
    green_after_ok: false,
    reason: '',
    output_tail: '',
  };
  if (!testCmd || !String(testCmd).trim()) {
    result.reason = 'missing_prove_test_command';
    return result;
  }

  const resolvedBaseRef = baseRef || 'origin/main';
  if (!isSafeGitRef(resolvedBaseRef)) {
    result.reason = 'unsafe_base_ref';
    return result;
  }

  let baseSha = '';
  const mb = runSync('git', [...SAFE_GIT, 'merge-base', resolvedBaseRef, 'HEAD'], { cwd, env, encoding: 'utf8', timeout: 15_000 });
  if (mb?.status === 0 && (mb.stdout || '').trim()) {
    baseSha = mb.stdout.trim();
  } else {
    const fb = runSync('git', [...SAFE_GIT, 'rev-parse', 'HEAD~1'], { cwd, env, encoding: 'utf8', timeout: 15_000 });
    if (fb?.status === 0 && (fb.stdout || '').trim()) {
      baseSha = fb.stdout.trim();
    }
  }
  if (!baseSha) {
    result.reason = 'unable_to_resolve_base_sha';
    return result;
  }
  result.base_sha = baseSha;

  let files = Array.isArray(testFiles) ? testFiles.map((f) => String(f || '').trim().replace(/\\/g, '/')).filter(Boolean) : [];
  if (files.length === 0) {
    const diffNames = runSync('git', [...SAFE_GIT, 'diff', '--name-only', baseSha, 'HEAD'], { cwd, env, encoding: 'utf8', timeout: 15_000 });
    const untracked = runSync('git', [...SAFE_GIT, 'ls-files', '--others', '--exclude-standard'], { cwd, env, encoding: 'utf8', timeout: 15_000 });
    const all = `${diffNames?.stdout || ''}\n${untracked?.stdout || ''}`
      .split(/\r?\n/)
      .map((s) => s.trim().replace(/\\/g, '/'))
      .filter(Boolean);
    files = [...new Set(all.filter((f) => TEST_FILE_RE.test(f)))];
  }
  result.test_files_checked = files;
  if (files.length === 0) {
    result.reason = 'no_test_files_changed';
    return result;
  }

  const tmpWt = mkdtempSync(join(tmpdir(), 'aegis-prove-'));
  try {
    const addWt = runSync('git', [...SAFE_GIT, 'worktree', 'add', '--detach', tmpWt, baseSha], { cwd, env, encoding: 'utf8', timeout: 30_000 });
    if (addWt?.status !== 0) {
      result.reason = 'worktree_add_failed';
      result.output_tail = tailBytes(`${addWt?.stdout || ''}${addWt?.stderr || ''}`);
      return result;
    }
    const realCwd = realpathSync(cwd);
    for (const rel of files) {
      if (rel.startsWith('/') || rel.startsWith('\\') || rel.includes(':') || rel.split('/').includes('..')) {
        result.reason = 'unsafe_test_file_path';
        return result;
      }
      const src = join(cwd, rel);
      if (!existsSync(src)) continue;
      if (lstatSync(src).isSymbolicLink()) {
        result.reason = 'symlink_test_file_forbidden';
        return result;
      }
      const realSrc = realpathSync(src);
      if (!realSrc.startsWith(realCwd + sep)) {
        result.reason = 'symlink_test_file_forbidden';
        return result;
      }
      const dst = join(tmpWt, rel);
      mkdirSync(dirname(dst), { recursive: true });
      copyFileSync(src, dst);
    }

    const beforeRes = execShellCommand(testCmd, { cwd: tmpWt, env, timeoutMs, runSync, platform });
    const beforeCode = beforeRes?.error ? 1 : (typeof beforeRes?.status === 'number' ? beforeRes.status : 1);
    result.before_exit_code = beforeCode;
    if (beforeCode === 0) {
      result.red_before_ok = false;
      result.reason = 'lazy_test_passed_on_base';
      result.output_tail = tailBytes(`REFUSED: test passed on base ${baseSha} without fix\n${beforeRes?.stdout || ''}${beforeRes?.stderr || ''}`);
      return result;
    }
    result.red_before_ok = true;
  } finally {
    runSync('git', [...SAFE_GIT, 'worktree', 'remove', '--force', tmpWt], { cwd, env, encoding: 'utf8', timeout: 15_000 });
    try { rmSync(tmpWt, { recursive: true, force: true }); } catch {}
  }

  const afterRes = execShellCommand(testCmd, { cwd, env, timeoutMs, runSync, platform });
  const afterCode = afterRes?.error ? 1 : (typeof afterRes?.status === 'number' ? afterRes.status : 1);
  result.after_exit_code = afterCode;
  result.green_after_ok = afterCode === 0;
  if (!result.green_after_ok) {
    result.reason = 'test_failed_on_head';
    result.output_tail = tailBytes(`${afterRes?.stdout || ''}${afterRes?.stderr || ''}`);
  }
  return result;
}

/**
 * Execute factory/risk.py strictly from the trusted base branch (git show <base>:factory/risk.py)
 * so an agent cannot tamper with risk rules inside its own PR. Fail-closed to "high" on error.
 */
export function runTamperProofRiskSort({
  cwd,
  baseRef = 'origin/main',
  headRef = 'HEAD',
  shadowMode = true,
  env,
  runSync = spawnSync,
}) {
  const failClosed = (reason) => ({
    risk_level: 'high',
    shadow_mode: Boolean(shadowMode),
    total_lines: 0,
    deleted_test_lines: 0,
    reasons: [reason],
    evaluated_from_ref: baseRef || 'origin/main',
  });

  const ref = baseRef || 'origin/main';
  if (!isSafeGitRef(ref) || !isSafeGitRef(headRef)) {
    return failClosed('unsafe_git_ref');
  }
  const show = runSync('git', [...SAFE_GIT, 'show', `${ref}:factory/risk.py`], {
    cwd,
    env,
    encoding: 'utf8',
    timeout: 15_000,
  });
  if (show?.status !== 0 || !(show.stdout || '').trim()) {
    return failClosed('risk_script_missing_on_trusted_base');
  }

  const pyBin = process.platform === 'win32' ? 'python' : 'python3';
  const proc = runSync(pyBin, ['-', '--base', ref, '--head', headRef], {
    cwd,
    env,
    input: show.stdout,
    encoding: 'utf8',
    timeout: 20_000,
  });
  if (proc?.error || proc?.status !== 0) {
    return failClosed(`risk_sorter_exec_failed:${proc?.error?.message || proc?.stderr || proc?.status}`);
  }
  try {
    const parsed = JSON.parse((proc.stdout || '').trim());
    const level = ['low', 'medium', 'high'].includes(parsed?.risk_level) ? parsed.risk_level : 'high';
    return {
      risk_level: level,
      shadow_mode: Boolean(shadowMode),
      total_lines: Number(parsed?.total_lines || 0),
      deleted_test_lines: Number(parsed?.deleted_test_lines || 0),
      reasons: Array.isArray(parsed?.reasons) ? parsed.reasons.map(String) : [],
      evaluated_from_ref: ref,
    };
  } catch {
    return failClosed('risk_sorter_invalid_json');
  }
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
 *     prove_red_green?: boolean,
 *     prove_test_command?: string,
 *     prove_test_files?: string[],
 *     proof_mode?: string,
 *     risk_sort?: boolean,
 *     risk_shadow_mode?: boolean,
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
  const proveRedGreen = Boolean(verifySpec.prove_red_green);
  const riskSortEnabled = Boolean(verifySpec.risk_sort);
  if (commands.length === 0 && maxAddedLines <= 0 && forbiddenPaths.length === 0 && !proveRedGreen && !riskSortEnabled) {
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

  let proveResult = null;
  if (proveRedGreen) {
    const remainingMs = Math.max(10_000, deadline - Date.now());
    proveResult = runRedBeforeGreenAfter({
      cwd,
      testCmd: verifySpec.prove_test_command || commands[0] || '',
      testFiles: verifySpec.prove_test_files || [],
      baseRef: verifySpec.base_ref || 'origin/main',
      env: cleanEnv,
      timeoutMs: remainingMs,
      runSync,
      platform,
    });
    if (!proveResult.red_before_ok || !proveResult.green_after_ok) {
      exitCode = 1;
      outputChunks.push(`prove(${proveResult.reason || 'failed'}): ${proveResult.output_tail}`);
    }
  }

  let suiteOk = true;
  if (exitCode === 0) {
    for (const cmd of commands) {
      const remainingMs = deadline - Date.now();
      if (remainingMs <= 0) {
        exitCode = 124;
        suiteOk = false;
        outputChunks.push(`verify timeout exceeded before: ${cmd}`);
        break;
      }
      const r = execShellCommand(cmd, { cwd, env: cleanEnv, timeoutMs: remainingMs, runSync, platform });
      const combined = `${r?.stdout || ''}${r?.stderr || ''}`.trim();
      if (r?.error) {
        exitCode = r.error.code === 'ETIMEDOUT' ? 124 : 1;
        suiteOk = false;
        outputChunks.push(`$ ${cmd}\n${combined || r.error.message}`);
        break;
      }
      if (typeof r?.status === 'number' && r.status !== 0) {
        exitCode = r.status;
        suiteOk = false;
        outputChunks.push(`$ ${cmd}\n${combined}`);
        break;
      }
      if (r?.status === null) {
        exitCode = r?.signal ? 128 : 1;
        suiteOk = false;
        outputChunks.push(`$ ${cmd}\nterminated by signal ${r?.signal || 'unknown'}\n${combined}`);
        break;
      }
    }
  } else {
    suiteOk = false;
  }

  const riskResult = riskSortEnabled
    ? runTamperProofRiskSort({
        cwd,
        baseRef: verifySpec.base_ref || 'origin/main',
        headRef: 'HEAD',
        shadowMode: verifySpec.risk_shadow_mode !== false,
        env: cleanEnv,
        runSync,
      })
    : null;

  const runtimeMs = Math.max(0, Date.now() - startedAt);
  const proveOk = !proveRedGreen || Boolean(proveResult?.red_before_ok && proveResult?.green_after_ok);
  const passed = exitCode === 0 && diffOk && forbiddenOk && proveOk && suiteOk;
  return {
    exit_code: exitCode,
    runtime_ms: runtimeMs,
    diff_added: diff.diffAdded,
    diff_deleted: diff.diffDeleted,
    max_added_lines: maxAddedLines,
    diff_ok: diffOk,
    forbidden_touched: forbiddenTouched,
    forbidden_ok: forbiddenOk,
    suite_ok: suiteOk,
    ...(proveResult ? {
      proof_mode: proveResult.proof_mode,
      base_sha: proveResult.base_sha,
      before_exit_code: proveResult.before_exit_code,
      after_exit_code: proveResult.after_exit_code,
      red_before_ok: proveResult.red_before_ok,
      green_after_ok: proveResult.green_after_ok,
      prove_reason: proveResult.reason,
    } : {}),
    ...(riskResult ? {
      risk_level: riskResult.risk_level,
      risk_shadow_mode: riskResult.shadow_mode,
      tests_lines_deleted: riskResult.deleted_test_lines,
      risk_reasons: riskResult.reasons,
    } : {}),
    passed,
    output_tail: passed ? '' : tailBytes(outputChunks.join('\n---\n')),
  };
}
