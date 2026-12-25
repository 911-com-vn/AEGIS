// node-daemon/auth_probe.mjs - engine auth-probe with unknown-does-not-guess
// (F-learnings Task 9; learned from OpenHands src/api/acp-service).
//
// A probe is a HINT for operators and the console, never a dispatch gate:
// an unknown status must NOT block a run (fail-closed stays with the R8
// preflight binary check). Probe commands follow the OpenHands acp-service
// discoveries:
//   - claude: "claude auth status --json" prints JSON; the CLI exits
//     non-zero when logged OUT, so we read the JSON and never the exit code.
//   - codex: "codex login status" writes to STDERR, so both streams are
//     merged before classification, and "not logged in" is matched first.
//   - agy/qodercli authenticate against vendor accounts with no status
//     command; deepseek is env-key driven. No probe -> no event emitted.


import { spawnSync } from 'node:child_process';
import { homedir } from 'node:os';
import { detectAccountDrift } from './account_drift.mjs';
import { resolveSessionCandidates } from './arch_p1_wave_m.mjs';
import { loadEnvelope, probeHeadlessKeyring } from './credential_envelope.mjs';
import { selectWindowsDpapiBackend } from './dpapi_helper.mjs';
import { createInFlightDedupe } from './concurrency_wave_h.mjs';

const authProbeDedupe = createInFlightDedupe();

/** Probe spec per engine id (mirrors docs/architecture/engine-provider-matrix.md sec 5). */
export const AUTH_PROBES = Object.freeze({
  claude: { cmd: 'claude', args: ['auth', 'status', '--json'], mode: 'json' },
  codex: { cmd: 'codex', args: ['login', 'status'], mode: 'text' },
  agy: { none: true },
  qodercli: { none: true },
  deepseek: { none: true },
  acp: { none: true },
  mock: { none: true },
});

/** True when the engine has a runnable auth probe (only these emit run.auth_probe). */
export function hasAuthProbe(engine) {
  const spec = AUTH_PROBES[engine];
  return Boolean(spec && !spec.none);
}

// claude auth status --json: {"loggedIn": bool, ...}. Exit non-zero when
// logged out, so the JSON - not the exit code - is the source.
export function classifyClaude(stdout) {
  let parsed;
  try {
    parsed = JSON.parse(String(stdout ?? '').trim());
  } catch {
    return { status: 'unknown', detail: 'claude auth status did not print parseable JSON (CLI missing or changed)' };
  }
  const loggedIn = parsed?.loggedIn;
  if (typeof loggedIn === 'boolean') {
    const email = typeof parsed?.email === 'string' ? parsed.email : undefined;
    const accountId = typeof parsed?.accountId === 'string' ? parsed.accountId : (typeof parsed?.orgId === 'string' ? parsed.orgId : undefined);
    return {
      status: loggedIn ? 'authenticated' : 'unauthenticated',
      detail: 'claude auth status JSON.loggedIn=' + loggedIn,
      ...(email ? { email } : {}),
      ...(accountId ? { accountId } : {}),
    };
  }
  return { status: 'unknown', detail: 'claude auth status JSON has no boolean loggedIn' };
}

// codex login status writes to STDERR; combine both streams and match
// "not logged in" BEFORE the generic "logged in" substring.
export function classifyCodex(combined) {
  const text = String(combined ?? '').toLowerCase();
  if (text.includes('not logged in')) return { status: 'unauthenticated', detail: 'codex login status: not logged in' };
  if (text.includes('logged in')) return { status: 'authenticated', detail: 'codex login status: logged in' };
  return { status: 'unknown', detail: 'codex login status produced no recognizable phrase (CLI missing?)' };
}

export function loadAuthCredentialEnvelope(env = process.env, { platform = process.platform } = {}) {
  const path = env.AEGIS_CREDENTIAL_ENVELOPE_PATH;
  const passphrase = env.AEGIS_KEYRING_KEY;
  const keyring = probeHeadlessKeyring({ platform, env });
  const dpapi = platform === 'win32'
    ? selectWindowsDpapiBackend({ languageMode: env.AEGIS_POWERSHELL_LANGUAGE_MODE || 'FullLanguage' })
    : null;
  if (!path || !passphrase) {
    return { loaded: false, credentials: null, keyring, dpapi };
  }
  try {
    const credentials = loadEnvelope(path, passphrase);
    return { loaded: true, credentials, keyring, dpapi };
  } catch (err) {
    return { loaded: false, credentials: null, error: err?.message ?? String(err), keyring, dpapi };
  }
}

// Probe one engine. opts.run injects the executor for tests; it must return
// {stdout, stderr, signal?, error?} synchronously (spawnSync semantics).
// opts.env forwards the engine's allowlisted env so gateway-style auth
// (ANTHROPIC_AUTH_TOKEN + BASE_URL) participates in the CLI's own check.
export async function probeAuthStatus(engine, opts = {}) {
  const spec = AUTH_PROBES[engine];
  if (!spec || spec.none) return { status: 'unknown', detail: 'no auth probe for engine ' + engine };
  const execProbe = async () => {
    const timeoutMs = opts.timeoutMs ?? 10000;
    const run = opts.run ?? ((cmd, args, syncOpts) => spawnSync(cmd, args, syncOpts));
    let res;
    try {
      res = run(spec.cmd, spec.args, { timeout: timeoutMs, encoding: 'utf8', env: opts.env });
    } catch (err) {
      return { status: 'unknown', detail: 'probe crashed: ' + (err?.message ?? String(err)) };
    }
    if (res?.error) {
      return { status: 'unknown', detail: 'probe did not run: ' + (res.error.code ?? res.error.message ?? 'unknown error') };
    }
    if (res?.signal) {
      return { status: 'unknown', detail: 'probe timed out after ' + timeoutMs + 'ms (' + res.signal + ')' };
    }
    const combined = String(res?.stdout ?? '') + '\n' + String(res?.stderr ?? '');
    const result = spec.mode === 'json' ? classifyClaude(res?.stdout, res?.stderr) : classifyCodex(combined);
    const sessionCandidates = resolveSessionCandidates(opts.homeDir || homedir(), engine);
    const drift = opts.expectedAccount
      ? detectAccountDrift(opts.expectedAccount, { email: result.email, accountId: result.accountId })
      : null;
    return {
      ...result,
      sessionCandidates,
      ...(drift ? { drift } : {}),
    };
  };
  if (opts.run) return execProbe();
  return authProbeDedupe(`auth:${engine}`, execProbe);
}
