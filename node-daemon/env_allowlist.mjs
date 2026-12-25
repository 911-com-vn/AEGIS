// node-daemon/env_allowlist.mjs — the credential boundary of a run.
//
// Adopted from Claude Managed Agents, whose structural fix is that provider
// tokens are "never reachable from the sandbox where Claude's generated code
// runs". AEGIS cannot go that far: the coding-agent CLI inside the container IS
// the model client, so it must hold a credential. What AEGIS can do is make the
// set of credentials exact and deliberate instead of pattern-matched.
//
// Before this module the daemon forwarded every variable matching
// /^(ANTHROPIC_|OPENAI_)/. That is a prefix match, so ANTHROPIC_ADMIN_KEY,
// OPENAI_ORG_ID, or anything else a tool happened to export with that prefix
// was pushed into the container too. engine_matrix.mjs already declares the
// exact authEnv per engine; this module is the only thing that reads it for
// forwarding.

import { authEnvFor } from './executors/engine_matrix.mjs';
import { buildChildProxyEnv } from './concurrency_wave_i.mjs';

/** Escape hatch for a deployment that genuinely needs one more variable. */
export const EXTRA_ENV_VAR = 'AEGIS_ENGINE_EXTRA_ENV';

/**
 * Parse $AEGIS_ENGINE_EXTRA_ENV (comma-separated names) into a clean list.
 * @param {Record<string, string|undefined>} env
 * @returns {string[]}
 */
export function extraEnvNames(env = process.env) {
  const raw = env?.[EXTRA_ENV_VAR];
  if (typeof raw !== 'string' || raw.trim() === '') return [];
  return raw
    .split(',')
    .map((s) => s.trim())
    .filter((s) => /^[A-Za-z_][A-Za-z0-9_]*$/.test(s));
}

/**
 * The environment handed to an agent process: the engine's declared authEnv,
 * plus any explicitly named extras. Only non-empty values are returned.
 *
 * @param {string} engine
 * @param {Record<string, string|undefined>} [env]
 * @returns {Record<string, string>}
 */
export function pickEngineEnv(engine, env = process.env) {
  const names = new Set([...authEnvFor(engine), ...extraEnvNames(env)]);
  const out = {};
  for (const name of names) {
    const value = env?.[name];
    if (typeof value === 'string' && value !== '') out[name] = value;
  }
  return out;
}

/**
 * Names that were NOT forwarded for this engine but look like credentials in
 * the ambient environment. The daemon logs these at debug level so an operator
 * can see that a key exists on the node yet is deliberately not reaching the
 * agent — the failure mode this replaces was silent over-forwarding.
 *
 * @param {string} engine
 * @param {Record<string, string|undefined>} [env]
 * @returns {string[]}
 */
export function withheldCredentialNames(engine, env = process.env) {
  const allowed = new Set([...authEnvFor(engine), ...extraEnvNames(env)]);
  return Object.keys(env ?? {})
    .filter((k) => !allowed.has(k))
    .filter((k) => /(KEY|TOKEN|SECRET|PASSWORD|CREDENTIAL)/i.test(k))
    .sort();
}

/**
 * Build allowlisted engine env plus safe child proxy env (preserving localhost NO_PROXY).
 */
export function buildSafeChildEnv(engine, env = process.env) {
  return {
    ...buildChildProxyEnv(env),
    ...pickEngineEnv(engine, env),
  };
}
