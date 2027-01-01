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
//
// F17 §8.2.1 (W13-W14) adds pure, testable seams here:
//   - tiered isolation (container|gvisor|microvm -> docker/runsc/kata-runtime)
//   - warm sandbox pool (AEGIS_SANDBOX_WARM_POOL_SIZE, default 0 = disabled)
//   - egress-broker credential boundary (container gets ONLY broker URL +
//     workload token, never a real provider API key)

import { pickEngineEnv } from './env_allowlist.mjs';
import { dockerMountList, dockerMountSpec } from './docker_path.mjs';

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

// --- F17 §8.1: runner labels (mirrors cluster.SanitizeLabels in Go) ---

const RUNNER_LABEL_RE = /^[a-z0-9][a-z0-9._:/-]{0,63}$/;
const MAX_RUNNER_LABELS = 64;

/**
 * Parse a comma-separated (or array) runner label list: trim, lowercase,
 * drop invalid tokens and duplicates, bound the count.
 * @param {string|string[]|undefined|null} raw
 * @returns {string[]}
 */
export function parseRunnerLabels(raw) {
  const parts = Array.isArray(raw) ? raw : String(raw ?? '').split(',');
  const seen = new Set();
  const out = [];
  for (const p of parts) {
    const l = String(p ?? '').trim().toLowerCase();
    if (!l || !RUNNER_LABEL_RE.test(l) || seen.has(l)) continue;
    seen.add(l);
    out.push(l);
    if (out.length >= MAX_RUNNER_LABELS) break;
  }
  return out;
}

// --- W13: tiered isolation. Never silently downgrade to plain docker. ---

/** Isolation tiers accepted by F17 (worker.Isolation* in Go). */
export const ISOLATIONS = Object.freeze(['container', 'gvisor', 'microvm']);

const ISOLATION_RUNTIMES = Object.freeze({
  container: null,       // standard docker runtime, no extra flag
  gvisor: 'runsc',       // gVisor OCI runtime
  microvm: 'kata-runtime', // Kata Containers (Firecracker-backed microVM)
});

/**
 * Normalize an isolation tier. Empty => "container" (default). Unknown tiers
 * throw instead of falling back to a weaker runtime.
 * @param {string|undefined|null} iso
 * @returns {'container'|'gvisor'|'microvm'}
 */
export function normalizeIsolation(iso) {
  const v = String(iso ?? '').trim().toLowerCase();
  if (!v) return 'container';
  if (!ISOLATIONS.includes(v)) {
    throw new Error(`unknown isolation tier "${iso}" (expected ${ISOLATIONS.join('|')})`);
  }
  return v;
}

/**
 * Docker runtime flags for an isolation tier. container => [] (unchanged argv),
 * gvisor => --runtime=runsc, microvm => --runtime=kata-runtime.
 * @param {string|undefined|null} iso
 * @returns {string[]}
 */
export function isolationRuntimeArgs(iso) {
  const tier = normalizeIsolation(iso);
  const runtime = ISOLATION_RUNTIMES[tier];
  return runtime ? [`--runtime=${runtime}`] : [];
}

/**
 * True when the node's advertised runner labels cover the requested isolation.
 * "container" needs no label; gvisor/microvm require "isolation:<tier>".
 * @param {string|undefined|null} iso
 * @param {string[]} labels
 */
export function nodeSupportsIsolation(iso, labels = []) {
  const tier = normalizeIsolation(iso);
  if (tier === 'container') return true;
  const set = new Set((Array.isArray(labels) ? labels : []).map((l) => String(l).trim().toLowerCase()));
  return set.has('isolation:' + tier);
}

// --- W14: egress credential boundary ---

/**
 * Decide the credential env a worker container receives.
 *
 * When egressBroker is OFF this is the existing allowlist boundary
 * (pickEngineEnv). When egressBroker is ON the container MUST NOT receive any
 * real provider credential: only AEGIS_BROKER_URL + AEGIS_WORKLOAD_TOKEN. The
 * broker lives outside the sandbox, verifies the workload token, enforces
 * policy/DLP and injects the real credential. Missing broker config fails
 * closed; there is no fallback to the real key.
 *
 * @param {string} engine
 * @param {Record<string, string|undefined>} nodeEnv
 * @param {{egressBroker?: boolean, brokerUrl?: string, workloadToken?: string}} [opts]
 * @returns {{ok: true, env: Record<string,string>} | {ok: false, error: string}}
 */
export function resolveContainerEnv(engine, nodeEnv = {}, opts = {}) {
  if (!opts || opts.egressBroker !== true) {
    // F20-F1 fail-closed: self-improvement runs (or any caller that declares
    // brokerRequired) must never fall back to the real provider key boundary.
    if (opts && (opts.brokerRequired === true || opts.contextKind === 'self_improvement')) {
      return { ok: false, error: 'egress_broker_required: self-improvement runs must use the egress broker boundary' };
    }
    return { ok: true, env: pickEngineEnv(engine, nodeEnv) };
  }
  const brokerUrl = String(opts.brokerUrl ?? '').trim();
  const workloadToken = String(opts.workloadToken ?? '').trim();
  if (!brokerUrl) {
    return { ok: false, error: 'egress_broker_misconfigured: AEGIS_BROKER_URL is not set on the node' };
  }
  if (!/^(https?|unix):\/\//i.test(brokerUrl)) {
    return { ok: false, error: 'egress_broker_misconfigured: AEGIS_BROKER_URL must be http(s):// or unix://' };
  }
  if (!workloadToken) {
    return { ok: false, error: 'egress_broker_misconfigured: run carries no workload token' };
  }
  return { ok: true, env: { AEGIS_BROKER_URL: brokerUrl, AEGIS_WORKLOAD_TOKEN: workloadToken } };
}

const EGRESS_HOST_RE = /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)+$/i;
const MAX_EGRESS_ALLOWLIST = 100;

/**
 * Validate a container HTTPS/443 egress allow-list (F17-Δ32).
 * Rejects wildcards, IP literals (including metadata 169.254.169.254),
 * localhost, schemes, ports, and lists over 100 entries (fail-closed).
 * @param {string[]} hosts
 * @returns {{ok: true, hosts: string[]} | {ok: false, error: string}}
 */
export function validateEgressAllowlist(hosts) {
  if (!Array.isArray(hosts) || hosts.length === 0) {
    return { ok: false, error: 'egress_allowlist_empty: at least one HTTPS host is required' };
  }
  if (hosts.length > MAX_EGRESS_ALLOWLIST) {
    return { ok: false, error: `egress_allowlist_too_large: max ${MAX_EGRESS_ALLOWLIST} hosts` };
  }
  const seen = new Set();
  const out = [];
  for (const raw of hosts) {
    const h = String(raw ?? '').trim().toLowerCase();
    if (!h || h.includes('://') || h.includes(':') || h.includes('/') || h.includes('*')) {
      return { ok: false, error: `egress_allowlist_invalid_host: ${raw}` };
    }
    if (h === 'localhost' || h.endsWith('.local') || h.endsWith('.internal') || /^\d+(?:\.\d+){3}$/.test(h)) {
      return { ok: false, error: `egress_allowlist_forbidden_host: ${h}` };
    }
    if (!EGRESS_HOST_RE.test(h)) {
      return { ok: false, error: `egress_allowlist_invalid_host: ${h}` };
    }
    if (!seen.has(h)) {
      seen.add(h);
      out.push(h);
    }
  }
  return { ok: true, hosts: out };
}

// --- W13: warm sandbox pool (default DISABLED, AEGIS_SANDBOX_WARM_POOL_SIZE=0) ---

export const MAX_WARM_POOL_SIZE = 64;

/**
 * Parse AEGIS_SANDBOX_WARM_POOL_SIZE. Default 0 (pool off); invalid/negative
 * values are treated as 0; values are clamped to MAX_WARM_POOL_SIZE.
 * @param {Record<string, string|undefined>} [env]
 * @returns {number}
 */
export function warmPoolSize(env = {}) {
  const raw = env?.AEGIS_SANDBOX_WARM_POOL_SIZE;
  if (raw === undefined || raw === null || String(raw).trim() === '') return 0;
  const n = Number.parseInt(String(raw).trim(), 10);
  if (!Number.isFinite(n) || n <= 0) return 0;
  return Math.min(n, MAX_WARM_POOL_SIZE);
}

/**
 * Pure warm-pool state machine. Pre-creates up to `size` sandboxes via
 * `create()`; `claim()` hands one out and immediately refills; `release(h)`
 * DESTROYS the handle and never returns it to the pool (no cross-run state
 * leak, W13). Docker plumbing is injected so this is unit-testable.
 *
 * @param {{size: number, create: () => Promise<any>, destroy?: (h: any) => Promise<void>, onWarn?: (m: string) => void}} opts
 */
export function createWarmPool(opts = {}) {
  const rawSize = Number(opts.size ?? 0);
  const target = Number.isFinite(rawSize) ? Math.max(0, Math.min(MAX_WARM_POOL_SIZE, Math.trunc(rawSize))) : 0;
  const create = opts.create;
  const destroy = opts.destroy;
  const onWarn = typeof opts.onWarn === 'function' ? opts.onWarn : () => {};
  const idle = [];
  const busy = new Set();
  const waiters = [];
  let pending = 0;
  let closed = false;

  const notify = () => {
    while (waiters.length) {
      const resolve = waiters.shift();
      resolve();
    }
  };

  function refill() {
    if (closed || typeof create !== 'function' || target === 0) return;
    while (idle.length + pending < target) {
      pending += 1;
      Promise.resolve()
        .then(() => create())
        .then((handle) => {
          pending -= 1;
          if (closed || handle === undefined || handle === null) {
            if (handle !== undefined && handle !== null && typeof destroy === 'function') {
              Promise.resolve(destroy(handle)).catch(() => {});
            }
            notify();
            return;
          }
          idle.push(handle);
          notify();
        }, (err) => {
          pending -= 1;
          onWarn('warm pool create failed: ' + (err?.message ?? err));
          notify();
        });
    }
  }

  async function claim() {
    if (closed || target === 0) return null;
    refill();
    if (idle.length === 0 && pending > 0) {
      await new Promise((resolve) => waiters.push(resolve));
    }
    if (idle.length === 0) return null;
    const handle = idle.shift();
    busy.add(handle);
    // The claimed sandbox is destroyed after the run, so replenish now.
    refill();
    return handle;
  }

  async function release(handle) {
    if (handle === undefined || handle === null) return;
    busy.delete(handle);
    // NEVER push the handle back into idle: a sandbox is single-use.
    try {
      if (typeof destroy === 'function') await destroy(handle);
    } catch (err) {
      onWarn('warm pool destroy failed: ' + (err?.message ?? err));
    }
    refill();
  }

  async function close() {
    closed = true;
    const leftovers = idle.splice(0, idle.length);
    for (const h of leftovers) {
      try {
        if (typeof destroy === 'function') await destroy(h);
      } catch (err) {
        onWarn('warm pool destroy failed on close: ' + (err?.message ?? err));
      }
    }
    notify();
  }

  const stats = () => ({ size: target, idle: idle.length, busy: busy.size, pending, closed });
  const activeNames = () => [...idle, ...busy].map((h) => h?.name).filter(Boolean);

  refill();

  return { claim, release, close, stats, activeNames, start: () => ({ size: target }) };
}

const LABEL_SAFE_RE = /[^A-Za-z0-9._:/-]/g;

/**
 * Build Docker management labels so the node container reaper only ever
 * touches containers created by this specific AEGIS node daemon.
 * Returns [] when nodeId is omitted (preserving legacy unit-test arg shapes).
 * @param {{nodeId?: string, runId?: string, kind?: string, expiresAtMs?: number}} [opts]
 * @returns {string[]}
 */
export function buildManagementLabelArgs(opts = {}) {
  const nodeId = String(opts?.nodeId ?? '').trim().replace(LABEL_SAFE_RE, '_');
  if (!nodeId) return [];
  const runId = String(opts?.runId ?? '').trim().replace(LABEL_SAFE_RE, '_');
  const kind = String(opts?.kind ?? 'agent').trim().toLowerCase().replace(LABEL_SAFE_RE, '_');
  const expiresAtMs = Number(opts?.expiresAtMs);
  const args = [
    '--label=aegis.managed=true',
    `--label=aegis.node_id=${nodeId}`,
  ];
  if (runId) args.push(`--label=aegis.run_id=${runId}`);
  if (kind) args.push(`--label=aegis.kind=${kind}`);
  if (Number.isFinite(expiresAtMs) && expiresAtMs > 0) {
    args.push(`--label=aegis.expires_at=${Math.trunc(expiresAtMs)}`);
  }
  return args;
}

/**
 * Build the full `docker run` argument list.
 * @param {{name: string, image: string, workspaceMount: string, sessionMount: string, network?: string, isolation?: string, nodeId?: string, runId?: string, expiresAtMs?: number, extra?: string[]}} opts
 * @returns {string[]}
 */
export function buildDockerArgs(opts) {
  const network = opts.network ?? 'bridge';
  const args = [
    'run', '-d', '--rm',
    `--name=${opts.name}`,
    ...buildManagementLabelArgs({ nodeId: opts.nodeId, runId: opts.runId, kind: 'docker', expiresAtMs: opts.expiresAtMs }),
    ...DEFAULT_FLAGS,
    ...isolationRuntimeArgs(opts.isolation),
    `--network=${network}`,
    `-v=${dockerMountSpec(opts.workspaceMount)}`,
    `-v=${dockerMountSpec(opts.sessionMount)}`,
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
 * @param {{name, image, workspaceMount, agentSessionsMount, claudeConfigMount, env, network, isolation}} opts
 * @returns {string[]}
 */
const READONLY_MEM_RE = /^\d+[kmg]$/i;

/**
 * Resolve Docker CPU/RAM/PID/tmpfs resource flags for an agent container based
 * on its `toolProfile` (Agno/Orca tiered sizing).
 * - `readonly` (review, security scan, triage, chat): lightweight 1.5 CPU /
 *   1536m RAM / 256 PIDs, no 3 GiB `/var/tmp` compiler scratch tmpfs.
 * - `write` / default (`implement`): full DEFAULT_FLAGS + `/var/tmp` compiler tmpfs.
 * @param {string|undefined|null} toolProfile
 * @param {Record<string, string|undefined>} [env]
 * @returns {string[]}
 */
export function resolveAgentResourceFlags(toolProfile, env = process.env) {
  if (String(toolProfile ?? '').trim().toLowerCase() === 'readonly') {
    const cpuRaw = Number(env?.AEGIS_READONLY_CPUS);
    const cpus = Number.isFinite(cpuRaw) && cpuRaw >= 0.5 && cpuRaw <= 16 ? cpuRaw : 1.5;
    const memRaw = String(env?.AEGIS_READONLY_MEMORY ?? '').trim();
    const mem = READONLY_MEM_RE.test(memRaw) ? memRaw : '1536m';
    const securityFlags = DEFAULT_FLAGS.filter(
      (f) => !f.startsWith('--cpus=') && !f.startsWith('--memory=') && !f.startsWith('--memory-swap=') && !f.startsWith('--pids-limit='),
    );
    return [
      `--cpus=${cpus}`,
      `--memory=${mem}`,
      `--memory-swap=${mem}`,
      '--pids-limit=256',
      ...securityFlags,
    ];
  }
  return [
    ...DEFAULT_FLAGS,
    // For compilers: they run the tests they build. The workspace already
    // allows running programs, so this gives an agent nothing new.
    '--tmpfs=/var/tmp:rw,exec,nosuid,size=3g',
  ];
}

export function buildAgentRunArgs(opts) {
  const network = opts.network ?? 'bridge';
  const envArgs = opts.env
    ? Object.entries(opts.env).map(([k, v]) => `-e=${k}=${v}`)
    : [];
  // Optional read-only mounts for the host Claude config (skills/plugins/
  // hooks/settings + .claude.json MCP servers) so the in-container Claude
  // Code inherits the host setup (arch §15.3). Each is a full `-v=...` arg.
  const claudeMounts = opts.claudeConfigMount
    ? dockerMountList(opts.claudeConfigMount).split('|').filter(Boolean).map((m) => `-v=${m}`)
    : [];
  const goVol = opts.goCacheVolume && VERIFY_CACHE_VOLUME_RE.test(opts.goCacheVolume)
    ? opts.goCacheVolume
    : '';
  const goCacheArgs = goVol
    ? [`-v=${goVol}:/cache`, '-e=GOCACHE=/cache/go-agent']
    : [];
  return [
    'run', '--rm',
    `--name=${opts.name}`,
    ...buildManagementLabelArgs({ nodeId: opts.nodeId, runId: opts.runId, kind: 'agent', expiresAtMs: opts.expiresAtMs }),
    ...resolveAgentResourceFlags(opts.toolProfile),
    ...isolationRuntimeArgs(opts.isolation),
    `--network=${network}`,
    `-v=${dockerMountSpec(opts.workspaceMount)}`,
    `-v=${dockerMountSpec(opts.agentSessionsMount)}`,
    ...goCacheArgs,
    ...claudeMounts,
    ...envArgs,
    opts.image,
    'node', '/app/agent-run.mjs',
  ];
}

const VERIFY_CACHE_VOLUME_RE = /^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$/;

/**
 * Parse AEGIS_VERIFY_CACHE_VOLUME. Empty/invalid returns '' so callers fall back
 * to an ephemeral container tmpfs cache (never cross-run bind-mount on /mnt/c).
 * @param {Record<string, string|undefined>} [env]
 * @returns {string}
 */
export function resolveVerifyCacheVolume(env = process.env) {
  const raw = String(env?.AEGIS_VERIFY_CACHE_VOLUME ?? '').trim();
  return VERIFY_CACHE_VOLUME_RE.test(raw) ? raw : '';
}

/**
 * Parse AEGIS_AGENT_GOCACHE_VOLUME (falling back to AEGIS_VERIFY_CACHE_VOLUME)
 * so agent containers share a fast ext4 Go build cache instead of cold-compiling
 * from scratch on every turn.
 * @param {Record<string, string|undefined>} [env]
 * @returns {string}
 */
export function resolveAgentGoCacheVolume(env = process.env) {
  const raw = String(env?.AEGIS_AGENT_GOCACHE_VOLUME ?? env?.AEGIS_VERIFY_CACHE_VOLUME ?? '').trim();
  return VERIFY_CACHE_VOLUME_RE.test(raw) ? raw : '';
}

/**
 * Args for a container that checks what an agent wrote. It has no network, no
 * credentials, and no mount but the commit under test and a build cache that
 * lives as long as the verification (or an operator-configured named volume for
 * fast ext4 Go build caching). /tmp may run programs, because compilers put the
 * tests they build there.
 * @param {{name: string, image: string, isolation?: string, dir: string, cache?: string, cacheVolume?: string, cpus?: number|string, omitCpus?: boolean, env?: Record<string, string>, command: string[]}} opts
 */
export function buildVerifyArgs({ name, image, isolation, dir, cache, cacheVolume, cpus, omitCpus = false, env = {}, command, nodeId = '', runId = '', expiresAtMs = 0 }) {
  const cpuRaw = omitCpus ? '' : (cpus ?? process.env.AEGIS_VERIFY_CPUS);
  const cpuNum = Number(cpuRaw);
  const cpuFlag = !omitCpus && Number.isFinite(cpuNum) && cpuNum >= 1 && cpuNum <= 64 ? `--cpus=${cpuNum}` : null;
  const flags = DEFAULT_FLAGS
    .filter((f) => !f.startsWith('--tmpfs=') && (!(omitCpus || cpuFlag) || !f.startsWith('--cpus=')));
  const vol = cacheVolume && VERIFY_CACHE_VOLUME_RE.test(cacheVolume) ? cacheVolume : '';
  const cacheArgs = vol
    ? [`-v=${vol}:/cache`, '-e=GOCACHE=/cache/go', '-e=GOTMPDIR=/tmp']
    : cache === 'tmpfs' || !cache
      ? ['--tmpfs=/cache:rw,exec,nosuid,size=4g', '-e=GOCACHE=/cache/go', '-e=GOTMPDIR=/cache']
      : [`-v=${dockerMountSpec(`${cache}:/cache`)}`, '-e=GOCACHE=/cache/go', '-e=GOTMPDIR=/cache'];
  return [
    'run', '--rm', `--name=${name}`,
    ...buildManagementLabelArgs({ nodeId, runId: runId || name, kind: 'verify', expiresAtMs }),
    ...(cpuFlag ? [cpuFlag] : []),
    ...flags,
    '--tmpfs=/tmp:rw,exec,nosuid,size=2g',
    ...isolationRuntimeArgs(isolation),
    '--network=none',
    `-v=${dockerMountSpec(`${dir}:/app/workspaces`)}`,
    ...cacheArgs,
    '-e=HOME=/tmp',
    ...Object.entries(env).map(([k, v]) => `-e=${k}=${v}`),
    '-w=/app/workspaces',
    image,
    ...command,
  ];
}

/**
 * Args for a single detached RAM-tmpfs verification session container.
 * Eliminates host bind-mount 9P I/O on Windows/WSL2 and avoids spawning
 * separate containers for red, green, suite, and hidden-test checks.
 * @param {{name: string, image: string, isolation?: string, cache?: string, cacheVolume?: string, cpus?: number|string, omitCpus?: boolean, holdSec?: number}} opts
 */
export function buildVerifySessionArgs({ name, image, isolation, cache, cacheVolume, cpus, omitCpus = false, holdSec = 1800, nodeId = '', runId = '', expiresAtMs = 0 }) {
  const cpuRaw = omitCpus ? '' : (cpus ?? process.env.AEGIS_VERIFY_CPUS);
  const cpuNum = Number(cpuRaw);
  const cpuFlag = !omitCpus && Number.isFinite(cpuNum) && cpuNum >= 1 && cpuNum <= 64 ? `--cpus=${cpuNum}` : null;
  const flags = DEFAULT_FLAGS
    .filter((f) => !f.startsWith('--tmpfs=') && (!(omitCpus || cpuFlag) || !f.startsWith('--cpus=')));
  const vol = cacheVolume && VERIFY_CACHE_VOLUME_RE.test(cacheVolume) ? cacheVolume : '';
  const cacheArgs = vol
    ? [`-v=${vol}:/cache`, '-e=GOCACHE=/cache/go', '-e=GOTMPDIR=/tmp']
    : cache === 'tmpfs' || !cache
      ? ['--tmpfs=/cache:rw,exec,nosuid,size=4g,mode=1777', '-e=GOCACHE=/cache/go', '-e=GOTMPDIR=/cache']
      : [`-v=${dockerMountSpec(`${cache}:/cache`)}`, '-e=GOCACHE=/cache/go', '-e=GOTMPDIR=/cache'];
  const sleepSec = Math.max(60, Math.min(3600, Math.trunc(Number(holdSec) || 1800)));
  return [
    'run', '-d', '--rm', `--name=${name}`,
    ...buildManagementLabelArgs({ nodeId, runId: runId || name, kind: 'verify_session', expiresAtMs }),
    ...(cpuFlag ? [cpuFlag] : []),
    ...flags,
    '--tmpfs=/tmp:rw,exec,nosuid,size=2g',
    '--tmpfs=/work:rw,exec,nosuid,size=2g,mode=1777',
    ...isolationRuntimeArgs(isolation),
    '--network=none',
    ...cacheArgs,
    '-e=HOME=/tmp',
    '-w=/work',
    image,
    'sh', '-c', `exec sleep ${sleepSec}`,
  ];
}

// --- warm sandbox args + docker pool implementation ---

/**
 * Build the args for a pre-warmed sandbox container. It is created ONCE and
 * kept alive; each claimed run executes inside it via `docker exec`, and the
 * container is removed after that single run (never shared between runs).
 * Only used for the default "container" isolation tier.
 * @param {{name, image, workspaceMount, agentSessionsMount, claudeConfigMount?, network?, isolation?}} opts
 * @returns {string[]}
 */
export function buildWarmSandboxArgs(opts) {
  const network = opts.network ?? 'bridge';
  const claudeMounts = opts.claudeConfigMount
    ? dockerMountList(opts.claudeConfigMount).split('|').filter(Boolean).map((m) => `-v=${m}`)
    : [];
  return [
    'run', '-d',
    `--name=${opts.name}`,
    ...buildManagementLabelArgs({ nodeId: opts.nodeId, runId: 'warmpool', kind: 'warmpool', expiresAtMs: opts.expiresAtMs }),
    ...DEFAULT_FLAGS,
    ...isolationRuntimeArgs(opts.isolation ?? 'container'),
    `--network=${network}`,
    `-v=${dockerMountSpec(opts.workspaceMount)}`,
    `-v=${dockerMountSpec(opts.agentSessionsMount)}`,
    ...claudeMounts,
    opts.image,
    'node', '-e', 'setInterval(()=>{}, 60000)',
  ];
}

/**
 * Build the `docker exec` args that run one dispatched job inside a claimed
 * warm sandbox. Env is passed per exec with -e so concurrent runs never share
 * process env.
 * @param {{name: string, env?: Record<string,string>}} opts
 * @returns {string[]}
 */
export function buildSandboxExecArgs(opts) {
  const envArgs = opts.env
    ? Object.entries(opts.env).map(([k, v]) => `-e=${k}=${v}`)
    : [];
  return ['exec', ...envArgs, opts.name, 'node', '/app/agent-run.mjs'];
}

/**
 * Resolve the docker CLI executable and prefix args.
 * Defaults to `docker`. Set `AEGIS_DOCKER_CMD` (e.g. `wsl -d Ubuntu-24.04 -- docker`
 * on Windows/WSL2 where docker.exe over tcp://127.0.0.1:2375 drops attached
 * stdout/stderr) to route container invocations through an unbuffered socket CLI.
 * @param {string[]} dockerArgs
 * @param {NodeJS.ProcessEnv} [env]
 * @returns {{cmd: string, args: string[]}}
 */
export function resolveDockerCommand(dockerArgs, env = process.env) {
  const raw = (env.AEGIS_DOCKER_CMD || '').trim();
  if (!raw) return { cmd: 'docker', args: dockerArgs };
  let parts;
  if (raw.startsWith('[')) {
    try {
      const parsed = JSON.parse(raw);
      if (Array.isArray(parsed) && parsed.length > 0) parts = parsed.map(String);
    } catch { /* fall back to whitespace split */ }
  }
  if (!parts) parts = raw.split(/\s+/).filter(Boolean);
  // On Windows/WSL2, `wsl ... -- <cmd>` runs the command through `/bin/bash -c`,
  // which breaks prompts containing backticks/quotes and exposes shell command
  // substitution (`$(...)`). Replace `--` with `--exec` so WSL executes docker
  // directly via execvp() with verbatim argv.
  if (parts.length >= 2 && /^(?:wsl|wsl\.exe)$/i.test(parts[0].split(/[\\/]/).pop() || '')) {
    const dashIdx = parts.indexOf('--');
    if (dashIdx > 0) {
      parts = [...parts];
      parts[dashIdx] = '--exec';
    }
  }
  return { cmd: parts[0], args: [...parts.slice(1), ...dockerArgs] };
}

export async function runDockerCapture(args, { stdio = ['ignore', 'pipe', 'pipe'] } = {}) {
  const { spawn } = await import('node:child_process');
  const spec = resolveDockerCommand(args);
  return await new Promise((resolve) => {
    let stdout = '';
    let stderr = '';
    let child;
    try {
      child = spawn(spec.cmd, spec.args, { stdio });
    } catch (e) {
      resolve({ ok: false, code: null, stdout: '', error: e.message });
      return;
    }
    if (child.stdout) {
      child.stdout.on('data', (d) => { stdout += d.toString('utf8'); });
    }
    if (child.stderr) {
      child.stderr.on('data', (d) => { stderr += d.toString('utf8'); });
    }
    child.on('error', (e) => resolve({ ok: false, code: null, stdout, error: e.message }));
    child.on('close', (code) => resolve({
      ok: code === 0,
      code,
      stdout,
      error: code === 0 ? '' : (stderr.trim().slice(0, 400) || ('docker exited ' + code)),
    }));
  });
}

async function runDocker(args, opts) {
  return runDockerCapture(args, opts);
}

/**
 * Docker-backed warm pool factory. `create` starts one sandbox per slot;
 * `destroy` removes a claimed sandbox completely with `docker rm -f`.
 * @param {{size: number, image: string, workspaceMount: string, agentSessionsMount: string, claudeConfigMount?: string, network?: string, onWarn?: Function}} opts
 */
export function createDockerWarmPool(opts = {}) {
  const stamp = `${process.pid}-${Date.now().toString(36)}`;
  let seq = 0;
  const onWarn = typeof opts.onWarn === 'function' ? opts.onWarn : () => {};
  return createWarmPool({
    size: opts.size,
    onWarn,
    create: async () => {
      const name = `aegis-warm-${stamp}-${++seq}`;
      const args = buildWarmSandboxArgs({
        name,
        image: opts.image,
        workspaceMount: opts.workspaceMount,
        agentSessionsMount: opts.agentSessionsMount,
        claudeConfigMount: opts.claudeConfigMount || '',
        network: opts.network || 'bridge',
        isolation: 'container',
        nodeId: opts.nodeId || '',
      });
      const r = await runDocker(args);
      if (!r.ok) throw new Error(r.error || ('docker exit ' + r.code));
      return { name };
    },
    destroy: async (handle) => {
      const r = await runDocker(['rm', '-f', handle.name], { stdio: ['ignore', 'ignore', 'ignore'] });
      if (!r.ok) throw new Error(r.error || ('docker exit ' + r.code));
    },
  });
}

/**
 * Stop the container of a cancelled run. Killing the attached docker CLI would
 * leave the container running, so the container itself is stopped by name.
 *
 * `docker run` may not have created the container yet when the cancel lands,
 * hence the retry while the run is still alive.
 *
 * @param {string} name
 * @param {{isAlive: () => boolean, docker?: Function, sleep?: Function, attempts?: number, graceSeconds?: number}} opts
 * @returns {Promise<boolean>} true once the container is stopped or already gone
 */
export async function stopContainer(name, opts) {
  const docker = opts.docker ?? runDocker;
  const sleep = opts.sleep ?? ((ms) => new Promise((r) => setTimeout(r, ms)));
  const attempts = opts.attempts ?? 20;
  for (let i = 0; i < attempts; i += 1) {
    if (!opts.isAlive()) return true;
    const r = await docker(['stop', '-t', String(opts.graceSeconds ?? 5), name]);
    if (r.ok) return true;
    await sleep(500);
  }
  if (!opts.isAlive()) return true;
  return (await docker(['rm', '-f', name])).ok;
}

// Runs inside the container. The agent is a child of agent-run.mjs, which is
// PID 1 or, in a warm sandbox, one process among others; `docker kill` reaches
// only PID 1, which ignores SIGINT. No double quotes: this crosses WSL.
export const INTERRUPT_AGENT_SCRIPT = [
  `const fs = require('node:fs');`,
  `const read = (f) => { try { return fs.readFileSync(f, 'utf8'); } catch { return ''; } };`,
  `const procs = fs.readdirSync('/proc').filter((d) => /^[0-9]+$/.test(d)).map((d) => ({`,
  `  pid: Number(d),`,
  `  script: read('/proc/' + d + '/cmdline').split(String.fromCharCode(0))[1] || '',`,
  `  ppid: Number(read('/proc/' + d + '/stat').split(') ').pop().split(' ')[1]),`,
  `}));`,
  `const runs = new Set(procs.filter((p) => p.script.endsWith('/agent-run.mjs')).map((p) => p.pid));`,
  `let sent = 0;`,
  `for (const p of procs) if (runs.has(p.ppid)) { try { process.kill(p.pid, 'SIGINT'); sent += 1; } catch {} }`,
  `process.exit(sent ? 0 : 3);`,
].join(' ');

/** Send SIGINT to the agent in a container. True once it was sent. */
export async function interruptContainer(name, { docker = runDocker } = {}) {
  return (await docker(['exec', name, 'node', '-e', INTERRUPT_AGENT_SCRIPT])).ok;
}

export async function spawnContainer(dockerArgs) {
  const { spawn } = await import('node:child_process');
  const spec = resolveDockerCommand(dockerArgs);
  return spawn(spec.cmd, spec.args, { stdio: ['ignore', 'pipe', 'pipe'] });
}
