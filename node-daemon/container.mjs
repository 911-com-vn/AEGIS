// node-daemon/container.mjs — Docker spawn with all arch §11.2 flags
//
// Responsibilities:
//   - Build the exact `docker run` argument vector from arch §11.2
//   - Spawn the container and stream stdout/stderr
//   - Send SIGINT on interrupt, reap on exit
//
// Real container spawning is done in Task 9 (Tini + tty) via
// child_process.spawn('docker', [...args]). This module exports the
// arg builder + a spawnContainer() helper.

/**
 * Default security flags from arch §11.2 (verbatim).
 * Order matters for `docker run`: tini-as-PID1 is set via image ENTRYPOINT.
 */
export const DEFAULT_FLAGS = Object.freeze([
  '--cpus=3.5',
  '--memory=6g',
  '--memory-swap=6g',
  '--pids-limit=512',
  '--user=10001:10001',
  '--cap-drop=ALL',
  '--security-opt',
  'no-new-privileges',
  '--read-only',
  '--tmpfs=/tmp:rw,noexec,nosuid,size=512m',
]);

/**
 * Build the full `docker run` argument list.
 * @param {{name: string, image: string, workspaceMount: string, sessionMount: string, network?: string, extra?: string[]}} opts
 * @returns {string[]}
 */
export function buildDockerArgs(opts) {
  const network = opts.network ?? 'bridge';
  const args = [
    'run', '-d', '--rm',
    `--name=${opts.name}`,
    ...DEFAULT_FLAGS,
    `--network=${network}`,
    `-v=${opts.workspaceMount}`,
    `-v=${opts.sessionMount}`,
    opts.image,
  ];
  if (opts.extra) args.push(...opts.extra);
  return args;
}

/**
 * Spawn a container. Returns a child handle with stdout/stderr streams.
 * Real lifecycle (SIGINT, reap) wired in Task 9.
 * @param {string[]} dockerArgs
 * @returns {object}  Node child_process handle
 */
/**
 * Build the docker-run args for §15.3 agent execution: FOREGROUND (no -d)
 * so the daemon captures the coding agent output, with the agent sessions
 * volume mounted so sessions persist across container restarts, plus the
 * run env (AEGIS_ENGINE/AEGIS_PROMPT/AEGIS_SESSION_ID + API keys), running
 * the in-container agent-run entry point.
 * @param {{name, image, workspaceMount, agentSessionsMount, claudeConfigMount, env, network}} opts
 * @returns {string[]}
 */
export function buildAgentRunArgs(opts) {
  const network = opts.network ?? 'bridge';
  const envArgs = opts.env
    ? Object.entries(opts.env).map(([k, v]) => `-e=${k}=${v}`)
    : [];
  // Optional read-only mounts for the host Claude config (skills/plugins/
  // hooks/settings + .claude.json MCP servers) so the in-container Claude
  // Code inherits the host setup (arch §15.3). Each is a full `-v=...` arg.
  const claudeMounts = opts.claudeConfigMount
    ? opts.claudeConfigMount.split('|').filter(Boolean).map((m) => `-v=${m}`)
    : [];
  return [
    'run', '--rm',
    `--name=${opts.name}`,
    ...DEFAULT_FLAGS,
    `--network=${network}`,
    `-v=${opts.workspaceMount}`,
    `-v=${opts.agentSessionsMount}`,
    ...claudeMounts,
    ...envArgs,
    opts.image,
    'node', '/app/agent-run.mjs',
  ];
}

export async function spawnContainer(dockerArgs) {
  const { spawn } = await import('node:child_process');
  return spawn('docker', dockerArgs, { stdio: ['ignore', 'pipe', 'pipe'] });
}
