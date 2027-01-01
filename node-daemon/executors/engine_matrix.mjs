// node-daemon/executors/engine_matrix.mjs — canonical engine descriptor table.
//
// SINGLE SOURCE OF TRUTH for how each coding agent is launched:
//   - placement    where it runs (worker container / host CLI / direct API)
//   - provider     which provider family it can talk to
//   - wireApi      which wire protocol it requires
//   - authEnv      which env vars carry its credentials/endpoint/model
//   - argv         the exact CLI arguments for a fresh vs a resumed session
//
// docs/architecture/engine-provider-matrix.md is the human-readable mirror of
// this table; tests/integration/engine_matrix_test.mjs fails when the two
// drift, the same test-enforced contract interceptor-matrix.md uses.
//
// Rationale for the placement split (see
// docs/architecture/aegis-container-agent-lessons.md §1):
//   - container: an installable Linux build exists (npm) and it must run under
//     the §11.2 isolation envelope.
//   - host:      the CLI ships only as a native macOS binary (Mach-O), so it
//     cannot run in the Linux worker image at all.
//   - api:       no CLI at all; the daemon calls the provider's HTTP API.

/** Where an engine can run. @type {readonly string[]} */
export const PLACEMENTS = Object.freeze(['container', 'host', 'api']);

/**
 * Engines launched inside the worker container. Anything not listed here is
 * NOT runnable from the image — see the placement field per engine.
 * @type {readonly string[]}
 */
export const CONTAINER_ENGINES = Object.freeze(['claude', 'codex']);

/** Default engine when a dispatch carries none. */
export const DEFAULT_ENGINE = 'claude';

/**
 * @typedef {object} EngineDescriptor
 * @property {string} command      executable name (empty for placement "api")
 * @property {'container'|'host'|'api'} placement
 * @property {string} provider     provider family this engine speaks
 * @property {string} wireApi      wire protocol the provider must expose
 * @property {string[]} authEnv    env vars forwarded into the container
 * @property {string[]} freshArgs  argv prefix for a NEW session (prompt appended)
 * @property {string[]} resumePrefix argv before the session id when resuming
 * @property {string[]} resumeSuffix argv between the session id and the prompt
 * @property {string[]|'api'|null} modelArgs argv template for the model selector
 *   ('api' = the model id is sent in the request body, not argv; null = no
 *   verified selector, so a dispatch asking for a model is refused - F17 §8.1)
 * @property {string[]|null} effortArgs argv template for reasoning effort
 *   (null = no verified effort selector; a dispatch asking for one is refused)
 * @property {string} note         non-obvious facts worth keeping next to the data
 * @property {{toolRestriction: 'allow+deny'|'sandbox'|'none'}} capabilities
 *   Optional capability surface (AO-style, data-driven): what this engine can
 *   enforce. toolRestriction 'allow+deny' = CLI accepts --allowedTools/--disallowedTools;
 *   'sandbox' = CLI accepts --sandbox <mode>; 'none' = no verified native mechanism.
 */

/** @type {Record<string, EngineDescriptor>} */
export const ENGINES = Object.freeze({
  claude: {
    command: 'claude',
    placement: 'container',
    provider: 'anthropic-compatible',
    wireApi: 'anthropic-messages',
    // The whole family is forwarded: a deployment may authenticate with
    // ANTHROPIC_API_KEY against Anthropic, or with ANTHROPIC_AUTH_TOKEN +
    // ANTHROPIC_BASE_URL against an Anthropic-compatible gateway.
    authEnv: ['ANTHROPIC_API_KEY', 'ANTHROPIC_AUTH_TOKEN', 'ANTHROPIC_BASE_URL', 'ANTHROPIC_MODEL', 'CLAUDE_CODE_OAUTH_TOKEN'],
    freshArgs: ['-p', '--continue'],
    resumePrefix: ['-p', '--resume'],
    resumeSuffix: [],
    // F17 §8.1 verified selectors: claude 2.1.270 --model <id> / --effort <level>.
    modelArgs: ['--model', '{model}'],
    effortArgs: ['--effort', '{level}'],
    note: 'Runs in the worker image; inherits host ~/.claude (skills/plugins/MCP) via the staging step.',
    capabilities: { toolRestriction: 'allow+deny' }, // claude 2.1.270 --disallowedTools/--allowedTools
  },
  codex: {
    command: 'codex',
    placement: 'container',
    provider: 'openai',
    wireApi: 'responses',
    authEnv: ['OPENAI_API_KEY', 'CODEX_API_KEY', 'OPENAI_BASE_URL'],
    freshArgs: ['exec', 'resume', '--last'],
    resumePrefix: ['exec', 'resume'],
    resumeSuffix: [],
    // F17 §8.1 verified selectors: codex exec -m <id> / -c model_reasoning_effort=<level>.
    modelArgs: ['-m', '{model}'],
    effortArgs: ['-c', 'model_reasoning_effort={level}'],
    note: 'Requires the Responses API. Providers exposing only /v1/chat/completions (e.g. MiniMax) need a translation proxy.',
    capabilities: { toolRestriction: 'sandbox' }, // codex exec 0.153.4 --sandbox read-only|workspace-write|danger-full-access
  },
  agy: {
    command: 'agy',
    placement: 'host',
    provider: 'vendor-native',
    wireApi: 'vendor-native',
    authEnv: [],
    freshArgs: ['--continue', '-p'],
    resumePrefix: ['--conversation'],
    resumeSuffix: ['-p'],
    // Verified live against agy 1.3.3: `--model <id>` / `--effort <level>`
    // must appear BEFORE `-p <prompt>` (otherwise `-p` consumes the flag).
    modelArgs: ['--model', '{model}'],
    effortArgs: ['--effort', '{level}'],
    note: 'Native binary; model/effort flags placed before -p.',
    capabilities: { toolRestriction: 'none' },
  },
  qodercli: {
    command: 'qodercli',
    placement: 'host',
    provider: 'qoder-account',
    wireApi: 'vendor-native',
    authEnv: [],
    freshArgs: ['-p', '--continue'],
    resumePrefix: ['-p', '--resume'],
    resumeSuffix: [],
    modelArgs: null,
    effortArgs: null,
    note: 'Native macOS binary; authenticates against the Qoder account, not an API key.',
    capabilities: { toolRestriction: 'none' },
  },
  acp: {
    command: '',
    placement: 'api',
    provider: 'acp',
    wireApi: 'acp',
    authEnv: [],
    freshArgs: [],
    resumePrefix: [],
    resumeSuffix: [],
    modelArgs: null,
    effortArgs: null,
    note: 'ACP wire engine: the daemon speaks JSON-RPC via executors/acp.mjs (initialize/session-new/session-prompt measured live 2026-09-14). Placement api = nothing to gate at preflight; session resume rides protocol loadSession. Pin claude-code-acp deps - SDK renamed to @agentclientprotocol/sdk.',
    capabilities: { toolRestriction: 'none' },
  },
  mock: {
    command: '',
    placement: 'api',
    provider: 'mock',
    wireApi: 'none',
    authEnv: [],
    freshArgs: [],
    resumePrefix: [],
    resumeSuffix: [],
    modelArgs: null,
    effortArgs: null,
    note: 'Keyless test engine: the daemon special-cases engine=mock before placement routing and runs executors/mock_engine.mjs (scripted events). Placement api = nothing to gate at preflight.',
    capabilities: { toolRestriction: 'none' },
  },
  deepseek: {
    command: '',
    placement: 'api',
    provider: 'deepseek',
    wireApi: 'openai-chat-completions',
    authEnv: ['DEEPSEEK_API_KEY', 'DEEPSEEK_BASE_URL', 'DEEPSEEK_MODEL'],
    freshArgs: [],
    resumePrefix: [],
    resumeSuffix: [],
    // R12: the model id is discovered from GET /models and sent in the request
    // body (deepseek.mjs); it is not a CLI flag. Effort is not supported.
    modelArgs: 'api',
    effortArgs: null,
    note: 'No CLI: node-daemon/executors/deepseek.mjs calls the HTTP API and persists history for §15.3 continuity.',
    capabilities: { toolRestriction: 'none' }, // no CLI, so no native tool restriction
  },
});

/** Reasoning levels accepted by the worker config (F17 §2). */
export const REASONING_LEVELS = Object.freeze(['low', 'medium', 'high']);

/** Safe model-id token: provider ids (dots, slashes, colon for tags, @). */
const MODEL_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$/;

function engineSpec(engine) {
  return ENGINES[engine] ?? ENGINES[DEFAULT_ENGINE];
}

/**
 * True when the engine has a verifiable way to receive a model id: either a
 * CLI selector (claude/codex) or the API request body (deepseek, R12).
 * mock/acp/agy/qodercli have no verified selector and must be refused.
 * @param {string} engine
 */
export function supportsModel(engine) {
  const sel = engineSpec(engine).modelArgs;
  return sel === 'api' || Array.isArray(sel);
}

/**
 * True when the engine has a verified reasoning-effort selector (claude/codex).
 * @param {string} engine
 */
export function supportsEffort(engine) {
  return Array.isArray(engineSpec(engine).effortArgs);
}

/**
 * Build the model-selector argv for an engine (F17 §8.1).
 * - claude: `--model <id>`
 * - codex:  `-m <id>`
 * - deepseek: [] — the model id travels in the request body, not argv
 * - mock/acp/agy/qodercli: throws (no verified selector, never silently dropped)
 * Empty/absent model returns [] so the default argv is unchanged.
 * @param {string} engine
 * @param {string} [model]
 * @returns {string[]}
 */
export function modelArgs(engine, model) {
  if (model === undefined || model === null) return [];
  const m = String(model).trim();
  if (!m) return [];
  if (!supportsModel(engine)) {
    throw new Error(`engine "${engine}" has no verified model selector; refusing model "${m}"`);
  }
  if (!MODEL_ID_RE.test(m)) {
    throw new Error(`invalid model id "${m}"`);
  }
  const spec = engineSpec(engine);
  if (spec.modelArgs === 'api') return [];
  return spec.modelArgs.map((t) => t.replace('{model}', m));
}

/**
 * Build the reasoning-effort argv for an engine (F17 §8.1).
 * - claude: `--effort <level>`
 * - codex:  `-c model_reasoning_effort=<level>`
 * - any other engine: throws (no verified selector)
 * Empty/absent level returns [] so the default argv is unchanged.
 * @param {string} engine
 * @param {string} [level] low|medium|high
 * @returns {string[]}
 */
export function effortArgs(engine, level) {
  if (level === undefined || level === null) return [];
  const lv = String(level).trim().toLowerCase();
  if (!lv) return [];
  const spec = engineSpec(engine);
  if (!Array.isArray(spec.effortArgs)) {
    throw new Error(`engine "${engine}" has no verified reasoning-effort selector; refusing level "${level}"`);
  }
  if (!REASONING_LEVELS.includes(lv)) {
    throw new Error(`invalid reasoning level "${level}" (expected ${REASONING_LEVELS.join('|')})`);
  }
  return spec.effortArgs.map((t) => t.replace('{level}', lv));
}

/**
 * Build the CLI argv for an engine + optional session id (§15.3 resume).
 *
 * Using this instead of a per-engine switch is what keeps the code and
 * docs/architecture/engine-provider-matrix.md from drifting apart.
 *
 * F17 §8.1: opts.model / opts.reasoningLevel are inserted after the session
 * flags and before the prompt. With no opts the argv is byte-for-byte the old
 * argv (engine_matrix_test asserts this).
 *
 * @param {string} engine
 * @param {string} prompt
 * @param {string} [sessionId] empty/absent ⇒ fresh session
 * @param {{model?: string, reasoningLevel?: string, newSession?: boolean}} [opts]
 *   newSession: do not go on with the latest session either (agy, qodercli)
 * @returns {{command: string, args: string[]}}
 */
export function engineCommand(engine, prompt, sessionId, opts = {}) {
  const spec = engineSpec(engine);
  const selectors = [
    ...modelArgs(engine, opts.model),
    ...effortArgs(engine, opts.reasoningLevel),
  ];
  const baseArgs = sessionId
    ? [...spec.resumePrefix, sessionId, ...spec.resumeSuffix]
    : spec.freshArgs.filter((a) => !(opts.newSession && a === '--continue'));
  // If the CLI ends its prefix with `-p` (like agy 1.3.3), keep `-p` adjacent
  // to `prompt` so `-p` never swallows `--model`/`--effort`.
  const args = selectors.length && baseArgs[baseArgs.length - 1] === '-p'
    ? [...baseArgs.slice(0, -1), ...selectors, '-p', prompt]
    : [...baseArgs, ...selectors, prompt];
  return { command: spec.command || ENGINES[DEFAULT_ENGINE].command, args };
}

/**
 * True when the engine is expected to run inside the worker container.
 * @param {string} engine
 */
export function runsInContainer(engine) {
  return (ENGINES[engine] ?? ENGINES[DEFAULT_ENGINE]).placement === 'container';
}

/**
 * True when the daemon is explicitly running inside a hardware-isolated
 * microVM (e.g. Fly.io Firecracker) where nested Docker is unnecessary and
 * coding agents execute directly inside the microVM boundary.
 * @param {Record<string, string|undefined>} [env]
 */
export function isMicroVMHostExec(env = process.env) {
  return String(env?.AEGIS_MICROVM_HOST_EXEC ?? '').trim() === '1';
}

/**
 * Effective container placement check: preserves strict Docker isolation on
 * regular hosts (fail-closed) while allowing direct microVM execution when
 * AEGIS_MICROVM_HOST_EXEC=1 is explicitly set inside Firecracker burst VMs.
 * @param {string} engine
 * @param {Record<string, string|undefined>} [env]
 */
export function shouldUseContainer(engine, env = process.env) {
  return runsInContainer(engine) && !isMicroVMHostExec(env);
}

/**
 * The credential environment this engine is allowed to receive.
 *
 * This is the ONLY sanctioned source for "which env vars cross into the agent
 * process". The daemon used to forward by prefix (/^(ANTHROPIC_|OPENAI_)/),
 * which also swept in anything else sharing the prefix — an admin key, an org
 * id, a variable some other tool exported. Declaring the exact names here means
 * adding a credential is a deliberate edit to the matrix, and the doc mirror
 * plus engine_matrix_test.mjs keep it honest.
 *
 * @param {string} engine
 * @returns {string[]}
 */
export function authEnvFor(engine) {
  const spec = ENGINES[engine] ?? ENGINES[DEFAULT_ENGINE];
  return [...spec.authEnv];
}

/**
 * The optional capability surface of an engine (AEGIS-flavored version of AO's
 * optional capability interfaces). A consumer asks the engine what it can do
 * instead of carrying a parallel table - so adding an engine updates one row in
 * the matrix, and a capability the engine does not support is 'none' by default
 * rather than an omitted entry.
 *
 * @param {string} engine
 * @returns {{toolRestriction: 'allow+deny'|'sandbox'|'none'}}
 */
export function engineCapabilities(engine) {
  const cap = (ENGINES[engine] ?? ENGINES[DEFAULT_ENGINE]).capabilities;
  return { toolRestriction: cap?.toolRestriction || 'none' };
}
