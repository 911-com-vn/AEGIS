// node-daemon/executors/verify_commands.mjs - harness verification of a run
// (F16-Δ11 / F17-Δ30).
//
// The result travels in the daemon's own envelope and is never parsed from what
// the agent printed. Nothing that the agent wrote runs on the node: git works in
// a repository of the harness (trusted_repo.mjs), and the declared commands run
// in containers without network, credentials or any mount but the commit under
// test. If no container can run, verification fails.

import { spawn } from 'node:child_process';
import { chmod, lstat, mkdir, mkdtemp, readdir, rm } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { randomBytes } from 'node:crypto';
import { buildVerifyArgs, buildVerifySessionArgs, resolveDockerCommand, resolveVerifyCacheVolume } from '../container.mjs';
import { archive, checkout, snapshot, trustedGit } from './trusted_repo.mjs';

const MAX_OUTPUT_TAIL_BYTES = 4096;
const MAX_CAPTURE_BYTES = 8 * 1024 * 1024;
const DEFAULT_TIMEOUT_SEC = 300;
const MIN_TIMEOUT_SEC = 10;
const MAX_TIMEOUT_SEC = 1800;
const TEST_FILE_RE = /(?:^|\/)(?:tests?|test-fixtures)\/|(_test\.go|\.(?:test|spec)\.[cm]?[jt]sx?|_test\.py)$/i;
const DOCKER_CPU_RANGE_RE = /range of CPUs is from/i;

function commandsEqual(a, b) {
  return Array.isArray(a) && Array.isArray(b) && a.length === b.length && a.every((c, i) => c === b[i]);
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

function clampTimeoutMs(timeoutSec) {
  const n = Number(timeoutSec);
  const sec = Number.isFinite(n) && n > 0
    ? Math.max(MIN_TIMEOUT_SEC, Math.min(MAX_TIMEOUT_SEC, Math.trunc(n)))
    : DEFAULT_TIMEOUT_SEC;
  return sec * 1000;
}

function tailBytes(text, maxBytes = MAX_OUTPUT_TAIL_BYTES) {
  const buf = Buffer.from(String(text ?? ''), 'utf8');
  return buf.length <= maxBytes ? buf.toString('utf8') : buf.subarray(buf.length - maxBytes).toString('utf8');
}

/** Run a program without blocking the daemon. Never rejects. */
export function runProcess(cmd, args, { env, input = '', timeoutMs = 0, onTimeout } = {}) {
  return new Promise((resolve) => {
    const chunks = [];
    let size = 0;
    let timedOut = false;
    let timer;
    let child;
    const finish = (r) => { clearTimeout(timer); resolve({ output: Buffer.concat(chunks).toString('utf8'), timedOut, ...r }); };
    try {
      child = spawn(cmd, args, { env, windowsHide: true, stdio: ['pipe', 'pipe', 'pipe'] });
    } catch (err) {
      finish({ code: null, error: err });
      return;
    }
    const keep = (d) => {
      chunks.push(d);
      size += d.length;
      // Keep the end: that is where a test runner says what failed.
      while (size - chunks[0].length > MAX_CAPTURE_BYTES) size -= chunks.shift().length;
    };
    child.stdout.on('data', keep);
    child.stderr.on('data', keep);
    child.stdin.on('error', () => {});
    child.stdin.end(input);
    if (timeoutMs > 0) {
      timer = setTimeout(() => {
        timedOut = true;
        Promise.resolve(onTimeout?.()).finally(() => child.kill('SIGKILL'));
      }, timeoutMs);
    }
    child.on('error', (error) => finish({ code: null, error }));
    child.on('close', (code) => finish({ code }));
  });
}

const docker = (args, opts) => {
  const spec = resolveDockerCommand(args);
  return runProcess(spec.cmd, spec.args, opts);
};

// The container's user is not ours.
async function openToContainer(path) {
  const info = await lstat(path);
  if (info.isSymbolicLink()) return;
  if (!info.isDirectory()) {
    await chmod(path, info.mode & 0o111 ? 0o777 : 0o666);
    return;
  }
  await chmod(path, 0o777);
  for (const name of await readdir(path)) await openToContainer(join(path, name));
}

/**
 * Run commands one after the other on a checkout, in one container.
 * @returns {Promise<{code: number, output: string, unavailable: boolean}>}
 */
export async function runInSandbox({ dir, cache, cacheVolume, commands, env, image, isolation, timeoutMs, exec = docker }) {
  await openToContainer(dir);
  if (cache && cache !== 'tmpfs' && !cacheVolume) await openToContainer(cache);
  const name = `aegis-verify-${randomBytes(8).toString('hex')}`;
  // Each command is one argument, so none of them is parsed twice.
  const script = 'for c in "$@"; do echo "\\$ $c"; sh -c "$c" || exit $?; done';
  const nodeId = process.env.AEGIS_NODE_ID || '';
  const invoke = (omitCpus) => exec(
    buildVerifyArgs({ name, image, isolation, dir, cache, cacheVolume, omitCpus, env, nodeId, expiresAtMs: Date.now() + timeoutMs + 120_000, command: ['sh', '-c', script, 'verify', ...commands] }),
    {
      timeoutMs,
      onTimeout: () => exec(['kill', name], { timeoutMs: 20_000 }),
    },
  );
  let r = await invoke(false);
  if (!r.timedOut && !r.error && r.code === 125 && DOCKER_CPU_RANGE_RE.test(r.output ?? '')) {
    await exec(['rm', '-f', name], { timeoutMs: 20_000 }).catch(() => {});
    r = await invoke(true);
  }
  if (r.timedOut) return { code: 124, output: `${r.output}\nverify timeout exceeded`, unavailable: false };
  // 125: docker itself failed; it never ran the commands.
  if (r.error || r.code === null || r.code === 125) {
    return { code: 1, output: `verify_sandbox_unavailable: ${r.error?.message ?? r.output}`, unavailable: true };
  }
  return { code: r.code, output: r.output, unavailable: false };
}

/** Classify a change with factory/risk.py as the base commit has it. Fails closed to high. */
export async function sortRisk({ repo, base, commit, shadowMode = true }) {
  const result = (risk_level, deleted, reasons) => ({ risk_level, risk_shadow_mode: shadowMode, tests_lines_deleted: deleted, risk_reasons: reasons });
  let script;
  try {
    script = await trustedGit(repo, ['show', `${base}:factory/risk.py`]);
  } catch {
    return result('high', 0, ['risk_script_missing_on_trusted_base']);
  }
  const r = await runProcess(process.platform === 'win32' ? 'python' : 'python3', ['-I', '-', '--base', base, '--head', commit], {
    env: { PATH: process.env.PATH ?? '', SYSTEMROOT: process.env.SYSTEMROOT ?? '', HOME: '/nonexistent', GIT_DIR: repo,
      GIT_CONFIG_NOSYSTEM: '1', GIT_CONFIG_COUNT: '1', GIT_CONFIG_KEY_0: 'diff.renames', GIT_CONFIG_VALUE_0: 'false' },
    input: script,
    timeoutMs: 20_000,
  });
  try {
    const p = JSON.parse(r.output.trim());
    const level = ['low', 'medium', 'high'].includes(p.risk_level) ? p.risk_level : 'high';
    return result(level, Number(p.deleted_test_lines || 0), Array.isArray(p.reasons) ? p.reasons.map(String) : []);
  } catch {
    return result('high', 0, ['risk_sorter_failed']);
  }
}

/** Whether a stage asks for any check. */
export function wantsVerify(spec) {
  return Boolean(spec && typeof spec === 'object' && (spec.commands?.length || Number(spec.max_added_lines) > 0
    || spec.forbidden_paths?.length || spec.prove_red_green || spec.risk_sort || spec.hidden_tests));
}

/**
 * Create a single detached RAM-tmpfs verify container so commits are streamed
 * directly into /work/<slot> via `git archive` + `tar -xf -`, avoiding host
 * NTFS/9P bind-mount I/O and redundant container startups.
 */
export async function startVerifySession({ image, isolation, cache, cacheVolume, cpus, holdSec, timeoutMs, exec = docker }) {
  const name = `aegis-verify-${randomBytes(8).toString('hex')}`;
  const nodeId = process.env.AEGIS_NODE_ID || '';
  const startOnce = (omitCpus) => exec(
    buildVerifySessionArgs({ name, image, isolation, cache, cacheVolume, cpus, omitCpus, holdSec, nodeId, expiresAtMs: Date.now() + (holdSec + 120) * 1000 }),
    { timeoutMs: Math.min(timeoutMs, 60_000) },
  );
  let start = await startOnce(false);
  if (!start.timedOut && !start.error && start.code !== 0 && DOCKER_CPU_RANGE_RE.test(start.output ?? '')) {
    await exec(['rm', '-f', name], { timeoutMs: 20_000 }).catch(() => {});
    start = await startOnce(true);
  }
  if (start.timedOut) {
    await exec(['rm', '-f', name], { timeoutMs: 20_000 }).catch(() => {});
    return { unavailable: false, timedOut: true, output: `${start.output}\nverify timeout exceeded` };
  }
  if (start.error || start.code === null || start.code !== 0) {
    return { unavailable: true, output: `verify_sandbox_unavailable: ${start.error?.message ?? start.output}` };
  }
  const stage = async (slot, tarBuf, stageTimeoutMs) => {
    const r = await exec(['exec', '-i', name, 'sh', '-c', `mkdir -p "/work/${slot}" && tar -xf - -C "/work/${slot}"`], {
      input: tarBuf,
      timeoutMs: Math.min(stageTimeoutMs, 120_000),
    });
    if (r.error || r.code !== 0) {
      throw new Error(`stage ${slot} failed: ${r.error?.message ?? r.output}`);
    }
  };
  const run = async (slot, commands, env = {}, runTimeoutMs = timeoutMs) => {
    const script = 'for c in "$@"; do echo "\\$ $c"; sh -c "$c" || exit $?; done';
    const envFlags = Object.entries(env ?? {}).flatMap(([k, v]) => ['-e', `${k}=${v}`]);
    const r = await exec(['exec', '-w', `/work/${slot}`, ...envFlags, name, 'sh', '-c', script, 'verify', ...commands], {
      timeoutMs: runTimeoutMs,
      onTimeout: () => exec(['rm', '-f', name], { timeoutMs: 20_000 }),
    });
    if (r.timedOut) return { code: 124, output: `${r.output}\nverify timeout exceeded`, unavailable: false };
    if (r.error || r.code === null || r.code === 125) {
      return { code: 1, output: `verify_sandbox_unavailable: ${r.error?.message ?? r.output}`, unavailable: true };
    }
    return { code: r.code, output: r.output, unavailable: false };
  };
  const dispose = async () => {
    await exec(['rm', '-f', name], { timeoutMs: 20_000 }).catch(() => {});
  };
  return { unavailable: false, timedOut: false, name, stage, run, dispose };
}

/**
 * Verify what a run left in its checkout.
 *
 * @param {{
 *   repo: string,        the harness repository of the checkout
 *   dir: string,         the checkout, owned by the agent
 *   spec: {commands?: string[], timeout_sec?: number, max_added_lines?: number, forbidden_paths?: string[],
 *     prove_red_green?: boolean, prove_test_command?: string, prove_test_files?: string[],
 *     risk_sort?: boolean, risk_shadow_mode?: boolean,
 *     hidden_tests?: {ref: string, paths: string[], command: string}},
 *   image: string, isolation?: string, tmp?: string, useTmpfs?: boolean, exec?: Function,
 * }} opts
 */
export async function runHarnessVerify({ repo, dir, spec, image, isolation, tmp = tmpdir(), useTmpfs, exec = docker }) {
  if (!wantsVerify(spec)) return null;
  const startedAt = Date.now();
  const deadline = startedAt + clampTimeoutMs(spec.timeout_sec);
  const left = () => Math.max(1_000, deadline - Date.now());
  const list = (v) => (Array.isArray(v) ? v.map((s) => String(s ?? '').trim()).filter(Boolean) : []);
  const commands = list(spec.commands);
  const maxAdded = Math.max(0, Math.trunc(Number(spec.max_added_lines) || 0));

  const asContainerUser = (where, command) => exec(buildVerifyArgs({
    name: `aegis-files-${randomBytes(8).toString('hex')}`, image, isolation, dir: where, nodeId: process.env.AEGIS_NODE_ID || '', expiresAtMs: Date.now() + 180_000, command: ['sh', '-c', command],
  }), { timeoutMs: 60_000 });
  // The agent may have made files that only its own user can read.
  const snap = await snapshot({ repo, dir }).catch(async () => {
    await asContainerUser(dir, 'find . -user "$(id -u)" -exec chmod a+rwX {} +');
    return snapshot({ repo, dir });
  });
  const paths = snap.files.map((f) => f.path);
  const touched = matchForbiddenPaths(paths, list(spec.forbidden_paths));
  const out = {
    base_sha: snap.base, commit_sha: snap.commit, tree_sha: snap.tree, files_changed: paths.length,
    diff_added: snap.diffAdded, diff_deleted: snap.diffDeleted,
    max_added_lines: maxAdded, diff_ok: maxAdded === 0 || snap.diffAdded <= maxAdded,
    forbidden_touched: touched, forbidden_ok: touched.length === 0,
  };
  const output = [];
  let exitCode = 0;
  if (snap.unsupported.length) {
    exitCode = 1;
    output.push(`links and nested repositories are not allowed: ${snap.unsupported.slice(0, 10).join(', ')}`);
  }

  // These need no command to run, and a refused change is not worth testing.
  const worthTesting = exitCode === 0 && out.diff_ok && out.forbidden_ok;
  let proof = null;
  let hidden = {};
  const changedFilesEnv = { AEGIS_CHANGED_FILES: paths.join('\n') };
  const tmpfsEnv = String(process.env.AEGIS_VERIFY_TMPFS ?? '').trim();
  const preferTmpfs = typeof useTmpfs === 'boolean'
    ? useTmpfs
    : (exec === docker && (tmpfsEnv === '1' || (tmpfsEnv !== '0' && process.platform === 'win32')));
  if (worthTesting && (spec.prove_red_green || commands.length || spec.hidden_tests)) {
    const cacheVolume = resolveVerifyCacheVolume(process.env);
    const cache = cacheVolume ? '' : 'tmpfs';
    if (preferTmpfs) {
      const session = await startVerifySession({
        image, isolation, cache, cacheVolume, holdSec: Math.ceil(left() / 1000) + 60, timeoutMs: left(), exec,
      });
      if (session.unavailable || session.timedOut) {
        exitCode = session.timedOut ? 124 : 1;
        output.push(session.output);
        if (spec.prove_red_green) {
          proof = {
            proof_mode: 'red_green', before_exit_code: -1, after_exit_code: -1,
            red_before_ok: false, green_after_ok: false,
            prove_reason: session.timedOut ? 'timeout_on_base' : 'verify_sandbox_unavailable',
          };
          output.unshift(`prove: ${proof.prove_reason}`);
        }
      } else {
        try {
          const headTar = await archive({ repo, commit: snap.commit });
          await session.stage('head', headTar, left());

          let headAlreadyRanCommands = false;
          if (spec.prove_red_green) {
            proof = { proof_mode: 'red_green', before_exit_code: -1, after_exit_code: -1, red_before_ok: false, green_after_ok: false, prove_reason: '' };
            const wanted = list(spec.prove_test_files);
            const tests = snap.files.filter((f) => f.status !== 'D' && (wanted.length ? wanted.includes(f.path) : TEST_FILE_RE.test(f.path))).map((f) => f.path);
            const single = String(spec.prove_test_command ?? '').trim();
            const proving = tests.length && single ? [single] : commands.length ? commands : [single].filter(Boolean);
            const env = { ...changedFilesEnv, AEGIS_TEST_FILES: tests.join('\n') };
            if (!proving.length) proof.prove_reason = 'missing_prove_test_command';
            else {
              const baseTar = await archive({ repo, commit: snap.base });
              await session.stage('base', baseTar, left());
              if (tests.length) {
                const testTar = await archive({ repo, commit: snap.commit, paths: tests });
                await session.stage('base', testTar, left());
              }
              const red = await session.run('base', proving, env, left());
              proof.before_exit_code = red.code;
              if (red.unavailable) {
                proof.prove_reason = 'verify_sandbox_unavailable';
                output.push(red.output);
              } else if (red.code === 0) {
                proof.prove_reason = tests.length ? 'lazy_test_passed_on_base' : 'no_test_files_changed';
                output.push(tests.length ? `REFUSED: the new test also passes without the change\n${red.output}`
                  : 'REFUSED: add a test that fails without the change');
              } else if (red.code === 124) {
                proof.prove_reason = 'timeout_on_base';
                output.push(red.output);
              } else {
                proof.red_before_ok = true;
                const green = await session.run('head', proving, env, left());
                proof.after_exit_code = green.code;
                proof.green_after_ok = green.code === 0;
                if (proof.green_after_ok && commandsEqual(proving, commands)) {
                  headAlreadyRanCommands = true;
                }
                if (!proof.green_after_ok) {
                  proof.prove_reason = 'test_failed_on_head';
                  output.push(green.output);
                }
              }
            }
            if (!proof.green_after_ok) {
              exitCode = 1;
              output.unshift(`prove: ${proof.prove_reason}`);
            }
          }
          if (exitCode === 0 && commands.length && !headAlreadyRanCommands) {
            const suite = await session.run('head', commands, changedFilesEnv, left());
            exitCode = suite.code;
            if (exitCode !== 0) output.push(suite.output);
          }
          if (spec.hidden_tests) {
            await session.stage('graded', headTar, left());
            const hiddenTar = await archive({ repo, commit: spec.hidden_tests.ref, paths: list(spec.hidden_tests.paths) });
            await session.stage('graded', hiddenTar, left());
            const grade = await session.run('graded', [String(spec.hidden_tests.command)], changedFilesEnv, left());
            if (!grade.unavailable) hidden = { hidden_ok: grade.code === 0 };
          }
        } finally {
          await session.dispose();
        }
      }
    } else {
      const work = await mkdtemp(join(tmp, '.aegis-verify-'));
      try {
        const make = async (name) => { const p = join(work, name); await mkdir(p); return p; };
        const run = (where, cmds, env) => runInSandbox({ dir: where, cache, cacheVolume, commands: cmds, env, image, isolation, timeoutMs: left(), exec });
        const head = await make('head');
        await checkout({ repo, commit: snap.commit, dir: head });

        let headAlreadyRanCommands = false;
        if (spec.prove_red_green) {
          proof = { proof_mode: 'red_green', before_exit_code: -1, after_exit_code: -1, red_before_ok: false, green_after_ok: false, prove_reason: '' };
          const wanted = list(spec.prove_test_files);
          const tests = snap.files.filter((f) => f.status !== 'D' && (wanted.length ? wanted.includes(f.path) : TEST_FILE_RE.test(f.path))).map((f) => f.path);
          // Without a new test, the suite itself has to fail before the change and
          // pass with it: that is how a red branch is repaired.
          const single = String(spec.prove_test_command ?? '').trim();
          const proving = tests.length && single ? [single] : commands.length ? commands : [single].filter(Boolean);
          const env = { ...changedFilesEnv, AEGIS_TEST_FILES: tests.join('\n') };
          if (!proving.length) proof.prove_reason = 'missing_prove_test_command';
          else {
            const before = await make('base');
            await checkout({ repo, commit: snap.base, dir: before });
            if (tests.length) await checkout({ repo, commit: snap.commit, dir: before, paths: tests });
            const red = await run(before, proving, env);
            proof.before_exit_code = red.code;
            if (red.unavailable) {
              proof.prove_reason = 'verify_sandbox_unavailable';
              output.push(red.output);
            } else if (red.code === 0) {
              proof.prove_reason = tests.length ? 'lazy_test_passed_on_base' : 'no_test_files_changed';
              output.push(tests.length ? `REFUSED: the new test also passes without the change\n${red.output}`
                : 'REFUSED: add a test that fails without the change');
            } else if (red.code === 124) {
              proof.prove_reason = 'timeout_on_base';
              output.push(red.output);
            } else {
              proof.red_before_ok = true;
              const green = await run(head, proving, env);
              proof.after_exit_code = green.code;
              proof.green_after_ok = green.code === 0;
              if (proof.green_after_ok && commandsEqual(proving, commands)) {
                headAlreadyRanCommands = true;
              }
              if (!proof.green_after_ok) {
                proof.prove_reason = 'test_failed_on_head';
                output.push(green.output);
              }
            }
          }
          if (!proof.green_after_ok) {
            exitCode = 1;
            output.unshift(`prove: ${proof.prove_reason}`);
          }
        }
        if (exitCode === 0 && commands.length && !headAlreadyRanCommands) {
          const suite = await run(head, commands, changedFilesEnv);
          exitCode = suite.code;
          if (exitCode !== 0) output.push(suite.output);
        }
        if (spec.hidden_tests) {
          // In a checkout of their own, over whatever the agent put there. The
          // result is for the benchmark; it does not decide whether this passed.
          const graded = await make('graded');
          await checkout({ repo, commit: snap.commit, dir: graded });
          await checkout({ repo, commit: spec.hidden_tests.ref, dir: graded, paths: list(spec.hidden_tests.paths) });
          const grade = await run(graded, [String(spec.hidden_tests.command)], changedFilesEnv);
          if (!grade.unavailable) hidden = { hidden_ok: grade.code === 0 };
        }
      } finally {
        // What the commands created belongs to the container's user.
        await rm(work, { recursive: true, force: true }).catch(async () => {
          await chmod(work, 0o777);
          await asContainerUser(work, 'rm -rf -- ./*');
          await rm(work, { recursive: true, force: true }).catch(() => {});
        });
      }
    }
  }

  const suiteOk = worthTesting && exitCode === 0;
  const passed = suiteOk && (!spec.prove_red_green || Boolean(proof?.green_after_ok));
  if (passed) await trustedGit(repo, ['update-ref', 'refs/aegis/verified', snap.commit]);
  return {
    ...out,
    exit_code: exitCode,
    runtime_ms: Date.now() - startedAt,
    suite_ok: suiteOk,
    ...(proof ?? {}),
    ...hidden,
    ...(spec.risk_sort ? await sortRisk({ repo, base: snap.base, commit: snap.commit, shadowMode: spec.risk_shadow_mode !== false }) : {}),
    passed,
    output_tail: passed ? '' : tailBytes(output.join('\n---\n')),
  };
}
