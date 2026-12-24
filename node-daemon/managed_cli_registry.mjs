// node-daemon/managed_cli_registry.mjs — F17-Δ9 #7:
// Managed agent CLI fallback (user's own install always wins).

export const MANAGED_AGENT_CLI_IDS = Object.freeze([
  'claude', 'codex', 'opencode', 'opencode2', 'cursor', 'copilot', 'grok', 'kimi', 'omp',
]);

export function resolveAgentExecutable({ agent, userBinaryPath, managedBinaryPath }) {
  if (userBinaryPath) return { path: userBinaryPath, source: 'user', agent };
  if (managedBinaryPath) return { path: managedBinaryPath, source: 'managed', agent };
  return { path: null, source: 'missing', agent };
}
