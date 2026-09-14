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
    authEnv: ['ANTHROPIC_API_KEY', 'ANTHROPIC_AUTH_TOKEN', 'ANTHROPIC_BASE_URL', 'ANTHROPIC_MODEL'],
    freshArgs: ['-p', '--continue'],
    resumePrefix: ['-p', '--resume'],
    resumeSuffix: [],
    note: 'Runs in the worker image; inherits host ~/.claude (skills/plugins/MCP) via the staging step.',
    capabilities: { toolRestriction: 'allow+deny' }, // claude 2.1.270 --disallowedTools/--allowedTools
  },
  codex: {
    command: 'codex',
    placement: 'container',
    provider: 'openai',
    wireApi: 'responses',
    authEnv: ['OPENAI_API_KEY', 'OPENAI_BASE_URL'],
    freshArgs: ['exec', 'resume', '--last'],
    resumePrefix: ['exec', 'resume'],
    resumeSuffix: [],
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
    note: 'Native macOS binary — cannot be installed into the Linux worker image.',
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
    note: 'No CLI: node-daemon/executors/deepseek.mjs calls the HTTP API and persists history for §15.3 continuity.',
    capabilities: { toolRestriction: 'none' }, // no CLI, so no native tool restriction
  },
});

/**
 * Build the CLI argv for an engine + optional session id (§15.3 resume).
 *
 * Using this instead of a per-engine switch is what keeps the code and
 * docs/architecture/engine-provider-matrix.md from drifting apart.
 *
 * @param {string} engine
 * @param {string} prompt
 * @param {string} [sessionId] empty/absent ⇒ fresh session
 * @returns {{command: string, args: string[]}}
 */
export function engineCommand(engine, prompt, sessionId) {
  const spec = ENGINES[engine] ?? ENGINES[DEFAULT_ENGINE];
  const args = sessionId
    ? [...spec.resumePrefix, sessionId, ...spec.resumeSuffix, prompt]
    : [...spec.freshArgs, prompt];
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
