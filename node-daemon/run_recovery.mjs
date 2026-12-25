// node-daemon/run_recovery.mjs — mid-flight recovery for container runs.
//
// Adopted from Claude Managed Agents: a container that dies from an
// INFRASTRUCTURE fault is a tool-call error, not the end of the session. The
// harness may start a fresh container and let the agent continue, because the
// session log lives outside the container (arch §15.3: the session volume plus
// each engine’s resume flag).
//
// Contrast with an AGENT fault: the agent itself exited non-zero after having
// run. Retrying that would burn budget and repeat a real failure, so it is
// terminal.
//
// Everything here is a pure function or takes its clock/sleep by injection, so
// the retry policy is testable without Docker.

/** Terminal outcomes of one container attempt. */
export const OUTCOMES = Object.freeze({
  SUCCESS: 'success',
  INFRA_FAILURE: 'infra_failure',
  AGENT_FAILURE: 'agent_failure',
});

/**
 * Exit codes that mean "the container never got to do real work".
 *   125 docker run itself failed (bad flag, daemon down, image missing)
 *   126 command found but not executable
 *   127 command not found
 *   137 SIGKILL — usually the OOM killer or a node eviction
 *   143 SIGTERM — the runtime asked the container to stop
 * Anything else is treated as the agent’s own exit code.
 */
export const RETRYABLE_EXIT_CODES = Object.freeze([125, 126, 127, 137, 143]);

/**
 * Classify how a container attempt ended.
 *
 * `sawOutput` is the discriminator that matters: an agent that produced output
 * and THEN died on a retryable code is an agent fault, not an infrastructure
 * one. Without it, `docker run` refusing to start and an agent crashing would
 * look identical — which is exactly the gap this module closes.
 *
 * @param {{code?: number|null, signal?: string|null, spawnError?: string|null, sawOutput?: boolean}} r
 * @returns {string} one of OUTCOMES
 */
export function classifyExit(r = {}) {
  const { code = null, signal = null, spawnError = null, sawOutput = false } = r;
  if (spawnError) return OUTCOMES.INFRA_FAILURE;
  if (signal) return OUTCOMES.INFRA_FAILURE;
  if (code === 0) return OUTCOMES.SUCCESS;
  if (code === null) return OUTCOMES.INFRA_FAILURE;
  if (RETRYABLE_EXIT_CODES.includes(code) && !sawOutput) return OUTCOMES.INFRA_FAILURE;
  return OUTCOMES.AGENT_FAILURE;
}

/**
 * Bounded retry policy. Every bound exists so a broken node cannot spin
 * forever re-spawning containers: attempt count, per-delay ceiling, and a
 * total wall-clock ceiling.
 *
 * @param {object} [over]
 * @returns {{maxAttempts: number, baseDelayMs: number, maxDelayMs: number, maxTotalMs: number}}
 */
export function defaultRetryPolicy(over = {}) {
  return {
    maxAttempts: 3,
    baseDelayMs: 500,
    maxDelayMs: 8000,
    maxTotalMs: 120000,
    ...over,
  };
}

/**
 * Exponential backoff with a ceiling. `attempt` is 1-based, so the first
 * retry waits `baseDelayMs`.
 */
export function backoffDelay(attempt, policy) {
  const p = { ...defaultRetryPolicy(), ...policy };
  const exp = p.baseDelayMs * Math.pow(2, Math.max(0, attempt - 1));
  return Math.min(exp, p.maxDelayMs);
}

/**
 * Decide whether another attempt is allowed.
 * @returns {{retry: boolean, reason: string}}
 */
export function shouldRetry(outcome, attempt, policy, elapsedMs) {
  const p = { ...defaultRetryPolicy(), ...policy };
  if (outcome !== OUTCOMES.INFRA_FAILURE) return { retry: false, reason: "outcome:" + outcome };
  if (attempt >= p.maxAttempts) return { retry: false, reason: "max_attempts" };
  if (elapsedMs >= p.maxTotalMs) return { retry: false, reason: "max_total_ms" };
  return { retry: true, reason: "infra_failure" };
}

const defaultSleep = (ms) => new Promise((r) => setTimeout(r, ms));

/**
 * Run `attempt` until it succeeds, fails as an agent fault, or the retry
 * policy is exhausted.
 *
 * The caller passes the SAME session id on every attempt, so a retry continues
 * the conversation instead of starting over (arch §15.3).
 *
 * @param {{attempt: (info: {attempt: number}) => Promise<object>, policy?: object,
 *          sleep?: (ms: number) => Promise<void>, now?: () => number,
 *          onEvent?: (e: object) => void, isCancelled?: () => boolean}} opts
 */
export async function runWithRecovery({ attempt, policy, sleep = defaultSleep, now = Date.now, onEvent = () => {}, isCancelled = () => false }) {
  const pol = defaultRetryPolicy(policy);
  const startedAt = now();
  let attemptNo = 0;
  let last = null;
  for (;;) {
    // A stopped container exits exactly like an infrastructure fault (137/143),
    // so without this check a cancelled run would be started again.
    if (isCancelled()) return { ok: false, attempts: attemptNo, last, exhausted: false, reason: 'cancelled' };
    attemptNo += 1;
    let res;
    try {
      res = await attempt({ attempt: attemptNo });
    } catch (err) {
      res = { code: null, signal: null, spawnError: err?.message ?? String(err), sawOutput: false };
    }
    const outcome = classifyExit(res);
    last = { ...res, outcome, attempt: attemptNo };
    if (isCancelled()) continue;

    if (outcome === OUTCOMES.SUCCESS) return { ok: true, attempts: attemptNo, last };
    if (outcome === OUTCOMES.AGENT_FAILURE) return { ok: false, attempts: attemptNo, last, exhausted: false, reason: "agent_failure" };

    const decision = shouldRetry(outcome, attemptNo, pol, now() - startedAt);
    if (!decision.retry) {
      onEvent({ type: "run.retry.exhausted", attempts: attemptNo, reason: decision.reason });
      return { ok: false, attempts: attemptNo, last, exhausted: true, reason: decision.reason };
    }
    onEvent({
      type: "run.retry.attempted",
      attempt: attemptNo,
      next_attempt: attemptNo + 1,
      max_attempts: pol.maxAttempts,
      reason: decision.reason,
      code: res.code ?? null,
      signal: res.signal ?? null,
    });
    await sleep(backoffDelay(attemptNo, pol));
  }
}

/** Read the retry policy from the environment so operators can tune a node. */
export function retryPolicyFromEnv(env = process.env) {
  const n = (v, d) => {
    const x = Number.parseInt(v ?? "", 10);
    return Number.isFinite(x) && x > 0 ? x : d;
  };
  return defaultRetryPolicy({
    maxAttempts: n(env.AEGIS_RUN_MAX_ATTEMPTS, 3),
    baseDelayMs: n(env.AEGIS_RUN_RETRY_BASE_MS, 500),
    maxDelayMs: n(env.AEGIS_RUN_RETRY_MAX_MS, 8000),
    maxTotalMs: n(env.AEGIS_RUN_RETRY_TOTAL_MS, 120000),
  });
}

// F17-Δ5 #3: Transient provider error retry & live retryUpdate emission.
export const DEFAULT_TRANSIENT_POLICY = Object.freeze({
  maxAttempts: 10,
  baseDelayMs: 500,
  maxDelayMs: 12000,
  maxTotalMs: 90000,
});

/**
 * Classify a provider/ACP error as transient (retryable) or fatal.
 * @returns {{ retryable: boolean, tag: 'provider.rate-limit'|'provider.internal'|'provider.timeout'|'fatal' }}
 */
export function classifyTransientError(err) {
  const status = Number(err?.status ?? err?.statusCode ?? 0);
  const msg = String(err?.message ?? err ?? '').toLowerCase();
  if (status === 429 || /\b429\b|rate[ _-]?limit|too many requests/.test(msg)) {
    return { retryable: true, tag: 'provider.rate-limit' };
  }
  if (status === 502 || status === 503 || status === 504 || /\b(502|503|504)\b|bad gateway|overloaded|service unavailable/.test(msg)) {
    return { retryable: true, tag: 'provider.internal' };
  }
  if (/etimedout|econnreset|socket hang up|timeout|timed out|network/.test(msg)) {
    return { retryable: true, tag: 'provider.timeout' };
  }
  return { retryable: false, tag: 'fatal' };
}

/**
 * Retry transient provider calls (502/504/timeout/429) up to ~10 attempts / ~90s,
 * emitting typed `retryUpdate` events for the UI EventStream.
 */
export async function runTransientWithRetry({ fn, policy, sleep = defaultSleep, now = Date.now, onRetryUpdate = () => {} }) {
  const pol = { ...DEFAULT_TRANSIENT_POLICY, ...(policy || {}) };
  const startedAt = now();
  let attempt = 0;
  for (;;) {
    attempt += 1;
    try {
      return await fn({ attempt });
    } catch (err) {
      const info = classifyTransientError(err);
      const elapsed = now() - startedAt;
      if (!info.retryable || attempt >= pol.maxAttempts || elapsed >= pol.maxTotalMs) {
        throw err;
      }
      const delayMs = backoffDelay(attempt, pol);
      onRetryUpdate({
        type: 'retryUpdate',
        tag: info.tag,
        attempt,
        max_attempts: pol.maxAttempts,
        delay_ms: delayMs,
        error: String(err?.message ?? err).slice(0, 240),
      });
      await sleep(delayMs);
    }
  }
}
