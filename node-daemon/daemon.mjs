#!/usr/bin/env node
// node-daemon/daemon.mjs — AEGIS Node Daemon entrypoint (arch §11.1)
//
// P2-F1 wiring: this was an unwired stub until now. The daemon
// connects to the gateway over WSS, subscribes to NATS for inbound
// dispatch, buffers events to disk for offline survival, and spawns
// a hardened Docker container for each accepted run.
//
// Responsibilities (per arch §11.1):
//  1. Hold outbound WSS tunnel to Gateway (Task 3)
//  2. Pull work when active=true (Task 9 standby)
//  3. Container lifecycle: create, attach volume, cgroups limit, cleanup (Task 5)
//  4. Process lifecycle: spawn, stream, interrupt, reap
//  5. Normalize engine output -> Envelope events (Task 2 + 6)
//  6. Manage worktree + lease (Task F8 — deferred to F8.1)
//  7. Buffer events to disk when Gateway down (Task 4)
//
// CLI flags: --node-id, --gateway-url, --workspace-mount, --nats-url.

import { SANDBOX_ENV } from './agent_sandbox.mjs';
import { redactNatsUrl } from './nats_url.mjs';
import minimist from 'minimist';
import { createTunnel, takeNodeToken, tunnelTLSFromEnv } from './tunnel.mjs';
import { connectNatsWithRetry } from './nats_client.mjs';
import { createEventOutbox } from './event_outbox.mjs';
import { classifyHostEof } from './eof_classify.mjs';
import { claimDispatch, refuseDispatch } from './dispatch_claim.mjs';
import { createEventBuffer } from './event_buffer.mjs';
import { runCodingAgent } from './executors/coding_agent.mjs';
import { runDeepSeek } from './executors/deepseek.mjs';
import { runMockEngine } from './executors/mock_engine.mjs';
import { runACPAgent, checkACPAgentCached, createNatsPermissionRequester, resolveACPPreset, buildOpenCodeConfigEnv } from './executors/acp.mjs';
import { createStagingLeaseManager } from './staging_lease.mjs';
import { preparePromptEnvelope } from './envelope_spillover.mjs';
import { createSubagentTracker, shouldDeferDoneForSubagent } from './executors/subagent_tracker.mjs';
import { scrubAgyEnvironment } from './agy_env_sanitizer.mjs';
import { createRunTemp, defaultTempRoot, sweepProviderTemp } from './provider_temp.mjs';
import { classifyProviderError, createQuotaWatch, diagnoseProviderOutput, lastErrorLines } from './diagnostics.mjs';
import { startEventLoopWatchdog, startHeartbeatLoop } from './watchdog.mjs';
import { createBreadcrumbRing } from './crash_breadcrumbs.mjs';
import { createEventLoopDelayProbe } from './event_loop_probe.mjs';
import { inspectWorkspaceKind } from './folder_workspace.mjs';
import { isBlockedRuntimeVersion, meetsMinimumRuntimeVersion } from './runtime_blocklist.mjs';
import { attachTransportMarker } from './relay_markers.mjs';
import { acquireInstanceLock } from './instance_lock.mjs';
import { createLifecycleGate } from './lifecycle_gate.mjs';
import { sampleMachineMetrics } from './machine_metrics.mjs';
import { createAdaptiveConcurrencyController, evaluateDispatchBackpressure } from './scheduler_guard.mjs';
import { resolveNodeSizing } from './node_auto_sizing.mjs';
import { createToolBudgetTracker, resolveEffectiveToolBudget } from './tool_budget.mjs';
import { createDaemonAsyncIoProbe } from './async_io_probe.mjs';
import { createBoundedLogWriter } from './bounded_log_writer.mjs';
import { createAckBatcher } from './ack_batch.mjs';
import { createOwnedResourceTracker } from './owned_runtime_cleanup.mjs';
import { measureDirBytes } from './disk_analysis.mjs';
import { reconcileSwarmChildren } from './swarm_kill.mjs';
import { createBackpressureQueue } from './stream_backpressure.mjs';
import { createRuntimeCircuitBreaker, windowsJobObjectConfig } from './arch_p0_wave_k.mjs';
import { checkEarlySafety, checkListenerBudget, mergeLivePolicyFlags, sanitizeSubagentId, selectPrunableVersions } from './arch_p1_wave_m.mjs';
import { formatDaemonProcessTitle } from './arch_p2_wave_n.mjs';
import { detectSystemCaBundle, createBusyDbThrottle, createPhysicalExitTracker, shouldIgnoreWatchPath } from './concurrency_wave_h.mjs';
import { shouldEnableCompileCache, timelineLanePriority } from './system_wave_j.mjs';
import { buildStallStackReport } from './stall_stack.mjs';
import { shouldBurstIdleExit, shouldIdleRestart } from './idle_restart.mjs';
import { checkCliUpdateAvailable } from './cli_update_check.mjs';
import { createCoalescedPass } from './coalesced_passes.mjs';
import { appendDynamicSection, buildHandoffPacket } from './handoff.mjs';
import { appendWorkStep } from './work_steps.mjs';
import { clipOutput, replayOf, runWithReplay, sessionIsHere, withReplay } from './session_replay.mjs';
import { writeAtomicJson } from './atomic_json.mjs';
import { isPathInsideWorkspace } from './workspace_sandbox_guard.mjs';
import { runToolHookFailOpen } from './interceptors/tool_hook_gate.mjs';
import {
  buildAgentRunArgs,
  resolveAgentGoCacheVolume,
  buildSandboxExecArgs,
  createDockerWarmPool,
  nodeSupportsIsolation,
  normalizeIsolation,
  resolveContainerEnv,
  parseRunnerLabels,
  runDockerCapture,
  spawnContainer,
  stopContainer,
  interruptContainer,
  warmPoolSize,
} from './container.mjs';
import {
  DEFAULT_REAPER_INTERVAL_MS,
  DEFAULT_WORKTREE_GC_INTERVAL_MS,
  parseContainerMaxTtlMs,
  parseWorktreeMaxBytes,
  pruneWorkspaceWorktrees,
  reapOrphanContainers,
} from './container_reaper.mjs';
import { engineEventType, parseClaudeStreamLine, runEnvelope, streamWrapperEvents, watchChild } from './interceptors/wrapper.mjs';
import { createRunCancelRegistry } from './run_cancel.mjs';
import { createLoopGuard, killProcessGroup } from './executors/acp_flavors.mjs';
import { buildAcpPoolKey, createAcpProcessPool } from './executors/acp_pool.mjs';
import { runWithRecovery, retryPolicyFromEnv, runTransientWithRetry } from './run_recovery.mjs';
import { containerOnlyMcpServers, resolveMcpProfile, syncClaudeStaging, verifyStagingReadability } from './claude_staging.mjs';
import { syncCodexStaging } from './codex_staging.mjs';
import { formatAcpMcpServers, gatewayMcpServer, RUN_TOKEN_ENV } from './mcp_adapter.mjs';
import { createNodeDecisionClient } from './decision_client.mjs';
import { sliceRelevantContext, triageVerifyFailureResult } from './executors/decision_context.mjs';
import { prepareWorkspace, temporaryHarness, workItemsDir } from './executors/workitem_workspace.mjs';
import { changeSubject, createChangeExport } from './change_export.mjs';
import { createVerifySemaphore } from './verify_semaphore.mjs';
import { runHarnessVerify, wantsVerify } from './executors/verify_commands.mjs';
import { checkFindings, createAnswer } from './executors/finding_evidence.mjs';
import { runsInContainer, isMicroVMHostExec, shouldUseContainer, supportsModel, supportsEffort, modelArgs, effortArgs } from './executors/engine_matrix.mjs';
import { buildSafeChildEnv, pickEngineEnv } from './env_allowlist.mjs';
import { planDispatch } from './interceptors/select.mjs';
import { preflightDispatch, probeRepoToolRequirements, createCachedImageProbe } from './preflight.mjs';
import { hasAuthProbe, loadAuthCredentialEnvelope, probeAuthStatus } from './auth_probe.mjs';
import { buildSelfImprovePrompt } from './executors/self_improve.mjs';
import { handleHookEventLine, startHookEventTail } from './hook_events.mjs';
import { policyForProfile, resolveEnginePolicy } from './tool_policy.mjs';
import { collectSecrets, createSecretScrubber, createStreamScrubber, scrubDeep } from './secret_scrub.mjs';
import { parseStandbyPayload, shouldSpawn, standbySubject } from './standby_gate.mjs';
import { existsSync, mkdtempSync, readdirSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { dirname, join } from 'node:path';
import { randomBytes } from 'node:crypto';
import { spawnSync } from 'node:child_process';

const DEFAULT_WORKER_IMAGE = 'company/aegis-worker:v2.0';

// The worker image must exist locally for a container-placed engine.
// This is the cheap dispatch-time gate; the deep binary check INSIDE the image
// stays in CI (scripts/verify-mcp-bins.sh), because probing the image per
// dispatch would cost a `docker run` each time.
function rawDockerImagePresent(image) {
  try {
    const r = spawnSync('docker', ['image', 'inspect', image], { stdio: 'ignore', timeout: 10_000 });
    return r.status === 0;
  } catch {
    return false;
  }
}

// In events that the daemon makes itself, these are its own words and hashes. A
// password such as "container" must not change them.
const DAEMON_FIELDS = new Set(['status', 'kind', 'engine', 'isolation', 'id', 'commit', 'sha256', 'base_sha', 'commit_sha', 'tree_sha']);

/** The field of an event whose text arrives in pieces cut at any point, or ''. */
function streamedField(type, ev) {
  if (type === 'run.output.delta' && typeof ev?.text === 'string') return 'text';
  if (type === 'run.note' && ev?.kind === 'thought' && typeof ev.detail === 'string') return 'detail';
  return '';
}

const cachedDockerImagePresent = createCachedImageProbe(rawDockerImagePresent, { ttlMs: 60_000 });
function dockerImagePresent(image) { return cachedDockerImagePresent(image); }

// Crockford base32 ULID alphabet for envelope event_id (arch §5.1).
const ULID_ALPH = '0123456789ABCDEFGHJKMNPQRSTVWXYZ';
function makeUlid() {
  let ts = Date.now();
  let s = '';
  for (let i = 0; i < 10; i++) { s = ULID_ALPH[ts % 32] + s; ts = Math.floor(ts / 32); }
  const bytes = randomBytes(16);
  for (const b of bytes) { s += ULID_ALPH[b % 32]; if (s.length === 26) break; }
  return s;
}


// Credential forwarding is deliberately NOT done here any more. It used to be a
// prefix match (/^(ANTHROPIC_|OPENAI_)/), which also forwarded anything else
// sharing the prefix. env_allowlist.mjs now takes the exact names from each
// engine's authEnv in engine_matrix.mjs, so the credential set is declared once
// and auditable (arch §11.2.2).

// Taken at startup, before anything can spawn a child process.
const nodeToken = takeNodeToken();

const argv = minimist(process.argv.slice(2), {
  string: ['gateway-url', 'node-id', 'workspace-mount', 'nats-url'],
  boolean: ['help'],
  alias: { h: 'help', u: 'gateway-url', n: 'node-id' },
  default: {
    'node-id': 'node_local_01',
    'gateway-url': process.env.AEGIS_GATEWAY_WSS_URL || 'ws://localhost:8443/aegis/v1/tunnel',
    // The workspace source must be a directory that actually exists. The old
    // hard-coded /var/data/workspaces does not exist on macOS, so Docker
    // created an empty root-owned dir and every agent ran with an empty
    // workspace (and, before agent-run.mjs set cwd, in the image's own
    // /app source tree). Order: --workspace-mount > $AEGIS_WORKSPACE_SRC >
    // the repo the daemon was launched from.
    'workspace-mount': process.env.AEGIS_WORKSPACE_SRC
      ? `${process.env.AEGIS_WORKSPACE_SRC}:/app/workspaces`
      : `${process.cwd()}:/app/workspaces`,
    'nats-url': process.env.AEGIS_NATS_URL || 'nats://localhost:4222',
  },
});

if (argv.help) {
  console.log(`aegis-node --node-id=<id> --gateway-url=<wss://...> [--workspace-mount=<src:dst:mode>] [--nats-url=<n>]

AEGIS Node Daemon — runs Coding Agents in hardened Docker containers.

Options:
  --node-id           Node identifier (default: node_local_01)
  --gateway-url       WebSocket endpoint (default: ws://localhost:8443/...)
  --workspace-mount   Bind mount src:dst:mode (default: /var/data/workspaces:...)
  --nats-url          NATS endpoint (default: nats://localhost:4222)
  -h, --help          Show this help`);
  process.exit(0);
}

console.log(`aegis-node starting
  node-id:        ${argv['node-id']}
  gateway-url:    ${argv['gateway-url']}
  workspace-mount: ${argv['workspace-mount']}
  nats-url:       ${redactNatsUrl(argv['nats-url'])}`);

// F17 §8.1 / W13: node runner labels (advertised over the tunnel so the
// gateway's PickNodeFor can match runnerLabels + isolation:*) and the optional
// pre-warmed sandbox pool. AEGIS_SANDBOX_WARM_POOL_SIZE defaults to 0, which
// keeps the existing per-run container path completely unchanged.
const microVMDirect = isMicroVMHostExec(process.env);
const runnerLabels = parseRunnerLabels(process.env.AEGIS_RUNNER_LABELS);
if (microVMDirect && !runnerLabels.includes('isolation:microvm')) {
  runnerLabels.push('isolation:microvm');
}
if (argv['node-id']) {
  process.env.AEGIS_NODE_ID = argv['node-id'];
}
const warmPoolTarget = warmPoolSize(process.env);
let warmPool = null;
if (warmPoolTarget > 0) {
  let warmClaudeMount = '';
  try {
    warmClaudeMount = syncClaudeStaging({ engine: 'claude', log: () => {} }).mount;
  } catch (err) {
    console.warn('aegis-node: warm pool claude staging failed:', err?.message ?? err);
  }
  warmPool = createDockerWarmPool({
    size: warmPoolTarget,
    nodeId: argv['node-id'],
    image: process.env.AEGIS_WORKER_IMAGE || DEFAULT_WORKER_IMAGE,
    workspaceMount: argv['workspace-mount'],
    agentSessionsMount: (process.env.AEGIS_AGENT_SESSIONS || '/var/data/agent_sessions') + ':/home/agent/.sessions',
    claudeConfigMount: warmClaudeMount,
    network: 'bridge',
    onWarn: (m) => console.warn('aegis-node: ' + m),
  });
  warmPool.start();
  console.log(`aegis-node: sandbox warm pool enabled size=${warmPoolTarget}`);
}
if (runnerLabels.length) {
  console.log(`aegis-node: runner labels: ${runnerLabels.join(',')}`);
}

// Preflight: a bind mount succeeds even when the container uid cannot READ
// the file (host ~/.claude.json is 0600), and Docker silently creates an empty
// directory when a mount source is missing. Both only surface later as "the
// agent has no MCP" / "the workspace is empty" — so say it now, loudly.
if (microVMDirect) {
  console.log('aegis-node: microVM direct execution enabled (AEGIS_MICROVM_HOST_EXEC=1); skipping Docker staging & reaper');
} else {
  const pre = verifyStagingReadability();
  if (pre.ok) {
    console.log(`aegis-node: staging preflight OK (${pre.checked.length} paths readable by uid 10001)`);
  } else {
    for (const p of pre.problems) console.warn(`aegis-node: staging preflight FAILED — ${p}`);
    console.warn('aegis-node: run `node node-daemon/healthcheck.mjs`; see lessons §3.2');
  }
}

// Per-arch §11.1: reconnect with exponential backoff + jitter.
// Heartbeats: 10s (3 missed = run.orphaned per arch §11.1).
const buffer = createEventBuffer({
  dir: mkdtempSync(join(process.env.TMPDIR || tmpdir(), 'aegis-events-')),
  maxBytes: 200 * 1024 * 1024, // 200MB ring
});

// createTunnel is synchronous; createNatsClient is async — wrap init
// in an IIFE so the rest of the module sees resolved values, not
// Promises. The factories return a no-op stub on connection failure,
// so the daemon runs in dev (no gateway, no NATS) without crashing.
let tunnel;
let nats;
let active = true;
const activeAcpRuns = new Map();
const stagingLeases = createStagingLeaseManager({
  leaseDir: join(process.env.AEGIS_AGENT_SESSIONS || '/var/data/agent_sessions', 'leases'),
});
const runCancels = createRunCancelRegistry({ log: (m) => console.warn(m) });
const initPromise = (async () => {
  const removedTmp = sweepProviderTemp(defaultTempRoot());
  if (removedTmp.length > 0) {
    console.log(`aegis-node: swept ${removedTmp.length} stale temp dir(s)`);
  }
  // F17-Δ5..Δ8 live runtime wiring: heartbeat watchdog, crash breadcrumbs,
  // event-loop lag probe, and workspace kind check.
  const breadcrumbs = createBreadcrumbRing(50);
  const wsInfo = inspectWorkspaceKind(process.env.AEGIS_WORKSPACE_SRC || process.cwd());
  breadcrumbs.add('startup', `node=${argv['node-id']} workspace=${wsInfo.kind}`);
  console.log(`aegis-node: workspace kind=${wsInfo.kind}`);
  const hbPath = join(process.env.AEGIS_AGENT_SESSIONS || tmpdir(), `heartbeat-${argv['node-id']}.json`);
  startHeartbeatLoop({ filePath: hbPath, intervalMs: 30_000 });
  // 911-688: worker-thread watchdog keeps detecting stalls while this thread is blocked.
  const loopWatchdog = startEventLoopWatchdog({ breadcrumbs });
  process.on('exit', () => loopWatchdog.stop());
  const daemonLog = createBoundedLogWriter(
    join(process.env.AEGIS_AGENT_SESSIONS || tmpdir(), `daemon-${argv['node-id']}.log`),
    { maxBytes: 2 * 1024 * 1024 },
  );
  // Real runtime wiring: owned cleanup tracker, disk analyzer, ACK batcher,
  // outbound backpressure queue, circuit breaker, and swarm child tracker.
  const ownedResources = createOwnedResourceTracker();
  const trackedChildPids = new Set();
  const runtimeBreaker = createRuntimeCircuitBreaker({ maxFailures: 3, cooldownMs: 60_000 });
  const eventBackpressure = createBackpressureQueue({ maxItems: 512, maxBytes: 2 * 1024 * 1024 });
  const ackBatcher = createAckBatcher({
    sendBatch: async (batch) => {
      daemonLog.write(`[${new Date().toISOString()}] ack_batch flushed=${batch.length}`);
    },
  });
  const sessionsBytes = measureDirBytes(process.env.AEGIS_AGENT_SESSIONS || tmpdir(), 2);
  const nodeMajor = Number(String(process.versions.node).split('.')[0]);
  const safety = checkEarlySafety({ nodeMajor, minMajor: 20 });
  const listenerCheck = checkListenerBudget(process.eventNames().reduce((n, ev) => n + process.listenerCount(ev), 0), 50);
  const caBundle = detectSystemCaBundle(process.env);
  const busyThrottle = createBusyDbThrottle();
  const exitTracker = createPhysicalExitTracker();
  const jobPolicy = windowsJobObjectConfig();
  const sessionsRoot = process.env.AEGIS_AGENT_SESSIONS || tmpdir();
  const outboxPath = join(sessionsRoot, `event-outbox-${argv['node-id']}.ndjson`);
  const hookSpoolPath = join(sessionsRoot, `hook-spool-${argv['node-id']}.ndjson`);
  const outbox = createEventOutbox({ path: outboxPath, client: () => nats });
  process.on('exit', () => outbox.persist());
  const workspaceRoot = process.env.AEGIS_WORKSPACE_SRC || process.cwd();
  let activeRunsCount = 0;
  const activeRunIds = new Set();
  const nodeSizing = resolveNodeSizing(process.env);
  if (nodeSizing.autoUsed && nodeSizing.profile) {
    const p = nodeSizing.profile;
    console.log(
      `aegis-node: auto-sizing (${p.platform}, ${p.cpuCount} vCPU, ${p.totalGiB} GiB RAM, ${p.freeGiB} GiB free) -> cap=${nodeSizing.maxConcurrency}, verify=${nodeSizing.verifyMaxConcurrency}, acp_pool=${nodeSizing.acpPoolConfig.maxIdle}, weight=${nodeSizing.weight}`,
    );
  }
  const acpPoolCfg = nodeSizing.acpPoolConfig;
  const acpPool = createAcpProcessPool({
    ...acpPoolCfg,
    destroy: (handle) => killProcessGroup(handle, 1_000),
  });
  if (acpPoolCfg.maxIdle > 0) {
    console.log(`aegis-node: ACP warm pool enabled max_idle=${acpPoolCfg.maxIdle} idle_ttl_ms=${acpPoolCfg.idleTtlMs} max_rss_mb=${acpPoolCfg.maxRssMb}`);
  }
  let reapedContainersTotal = 0;
  const containerMaxTtlMs = parseContainerMaxTtlMs(process.env);
  const worktreeMaxBytes = parseWorktreeMaxBytes(process.env);
  const verifyMaxConcurrency = nodeSizing.verifyMaxConcurrency;
  const verifySemaphore = createVerifySemaphore({ maxConcurrency: verifyMaxConcurrency });
  if (verifyMaxConcurrency > 0) {
    console.log(`aegis-node: verify semaphore enabled max_concurrency=${verifyMaxConcurrency}`);
  }
  let lastRunEndedAt = Date.now();
  let livePolicyFlags = {};

  try { process.title = formatDaemonProcessTitle(argv['node-id']); } catch {}
  daemonLog.write(`[${new Date().toISOString()}] startup node=${argv['node-id']} workspace=${wsInfo.kind} sessionsBytes=${sessionsBytes} breakerOpen=${runtimeBreaker.isOpen()} bpItems=${eventBackpressure.stats().buffered} safety=${safety.ok} listeners=${listenerCheck.count}/${listenerCheck.budget} compileCache=${shouldEnableCompileCache()} ca=${caBundle ? 'set' : 'default'} jobKill=${jobPolicy.killOnJobClose} ignoreNm=${shouldIgnoreWatchPath('node_modules/a.js')} busyReady=${typeof busyThrottle === 'function'} exitReady=${typeof exitTracker.canCleanWorkspace === 'function'}`);

  // #306/#309/#163: record non-blocking bootstrap/CLI marker atomically.
  try {
    const markerPath = join(sessionsRoot, `bootstrap-marker-${argv['node-id']}.json`);
    const firstRun = !existsSync(markerPath);
    writeAtomicJson(markerPath, {
      node_id: argv['node-id'],
      first_run: firstRun,
      engine: process.env.AEGIS_ENGINE || 'claude',
      seen_at: new Date().toISOString(),
    }, { mode: 0o600 });
  } catch (err) {
    daemonLog.write(`[${new Date().toISOString()}] bootstrap_marker_warn=${err?.message ?? err}`);
  }

  // Δ5 #16 / #42: check credential envelope + keyring/DPAPI posture without failing open/closed on absent file.
  const credStatus = loadAuthCredentialEnvelope(process.env);
  if (credStatus.keyring && !credStatus.keyring.ok) {
    console.warn(`aegis-node: ${credStatus.keyring.warning}`);
  }
  if (credStatus.dpapi && !credStatus.dpapi.ok) {
    console.warn(`aegis-node: ${credStatus.dpapi.error}`);
  }

  // #305: prune stale versioned runtime directories when AEGIS_RUNTIME_VERSIONS_DIR is configured.
  if (process.env.AEGIS_RUNTIME_VERSIONS_DIR && existsSync(process.env.AEGIS_RUNTIME_VERSIONS_DIR)) {
    try {
      const dirs = readdirSync(process.env.AEGIS_RUNTIME_VERSIONS_DIR).sort();
      const activeSet = new Set(process.env.AEGIS_ACTIVE_RUNTIME_VERSION ? [process.env.AEGIS_ACTIVE_RUNTIME_VERSION] : []);
      for (const oldVer of selectPrunableVersions(dirs, activeSet, 2)) {
        rmSync(join(process.env.AEGIS_RUNTIME_VERSIONS_DIR, oldVer), { recursive: true, force: true });
      }
    } catch { /* best effort */ }
  }

  // #81: non-blocking workspace repo tool requirements check.
  void probeRepoToolRequirements({ workspaceDir: workspaceRoot })
    .then((repoRes) => {
      if (repoRes.missing.length > 0) {
        daemonLog.write(`[${new Date().toISOString()}] repo_tools_missing=${repoRes.missing.join(',')}`);
      }
    })
    .catch(() => {});
  const asyncIoProbe = createDaemonAsyncIoProbe({
    targetPath: process.execPath,
    deadlineMs: 5_000,
    successCacheMs: 30_000,
    onTransition: (event, info) => {
      daemonLog.write(`[${new Date().toISOString()}] ${event} elapsedMs=${info.elapsedMs}`);
      console.warn(`aegis-node: ${event} elapsedMs=${info.elapsedMs}`);
    },
  });
  void asyncIoProbe.probe();
  const asyncIoTimer = setInterval(() => { void asyncIoProbe.probe(); }, 30_000);
  if (typeof asyncIoTimer.unref === 'function') asyncIoTimer.unref();
  ownedResources.register('async-io-timer', () => clearInterval(asyncIoTimer));
  ownedResources.register('ack-batcher', () => ackBatcher.flush?.());
  ownedResources.register('swarm-children', () => {
    if (trackedChildPids.size > 0) {
      reconcileSwarmChildren({
        trackedPids: [...trackedChildPids],
        aliveFn: (pid) => { try { process.kill(pid, 0); return true; } catch { return false; } },
        killFn: (pid) => { try { process.kill(pid, 'SIGTERM'); } catch {} },
      });
    }
  });
  ownedResources.register('instance-lock', () => instLock.release());
  const lockPath = join(process.env.AEGIS_AGENT_SESSIONS || tmpdir(), `lock-${argv['node-id']}.json`);
  const instLock = acquireInstanceLock(lockPath, { nodeId: argv['node-id'] });
  if (!instLock.ok) {
    console.error(`aegis-node: another daemon already holds ${lockPath} (pid=${instLock.holderPid})`);
    process.exit(1);
  }
  const lifecycle = createLifecycleGate();
  const cleanupLock = () => {
    lifecycle.beginDrain();
    void ownedResources.cleanupAll();
  };
  let shuttingDown = false;
  const gracefulShutdown = (signal) => {
    if (shuttingDown) return;
    shuttingDown = true;
    console.log(`aegis-node: received ${signal}, shutting down`);
    cleanupLock();
    const forceExit = setTimeout(() => process.exit(0), 5_000);
    if (typeof forceExit.unref === 'function') forceExit.unref();
    Promise.allSettled([
      Promise.resolve(tunnel?.close?.()),
      Promise.resolve(nats?.close?.()),
      Promise.resolve(buffer?.close?.()),
      Promise.resolve(warmPool?.close?.()),
      Promise.resolve(acpPool?.closeAll?.()),
    ]).finally(() => process.exit(0));
  };
  process.once('SIGINT', () => gracefulShutdown('SIGINT'));
  process.once('SIGTERM', () => gracefulShutdown('SIGTERM'));
  const readDarwinVmStat = process.platform === 'darwin'
    ? () => {
        const res = spawnSync('/usr/bin/vm_stat', [], { encoding: 'utf8', timeout: 1500 });
        return res.status === 0 ? res.stdout : '';
      }
    : null;
  const metrics = sampleMachineMetrics({ readDarwinVmStat });
  if (metrics.alerts.length > 0) {
    console.warn(`aegis-node: machine alerts: ${metrics.alerts.join(', ')}`);
  }
  const lagProbe = createEventLoopDelayProbe({ warnThresholdMs: 500 });
  const lagTimer = setInterval(() => {
    const s = lagProbe.sample(5000);
    if (s.stalled) {
      const stallReport = buildStallStackReport({ lagMs: s.lagMs });
      breadcrumbs.add('lag', `event-loop lag ${s.lagMs}ms`);
      daemonLog.write(`[${stallReport.ts}] stall lagMs=${stallReport.lagMs} frames=${JSON.stringify(stallReport.frames.slice(0, 5))}`);
      console.warn(`aegis-node: event-loop lag ${s.lagMs}ms (stalls=${s.stallCount})`);
    }
  }, 5000);
  if (typeof lagTimer.unref === 'function') lagTimer.unref();

  const maxIdleRssMb = Number(process.env.AEGIS_IDLE_RESTART_MAX_RSS_MB || 0);
  if (Number.isFinite(maxIdleRssMb) && maxIdleRssMb > 0) {
    const idleRestartTimer = setInterval(() => {
      const rssBytes = process.memoryUsage().rss;
      if (shouldIdleRestart({
        activeRuns: activeRunsCount + activeAcpRuns.size,
        idleMs: Date.now() - lastRunEndedAt,
        rssBytes,
        maxRssBytes: maxIdleRssMb * 1024 * 1024,
      })) {
        daemonLog.write(`[${new Date().toISOString()}] idle_restart rss=${rssBytes}`);
        cleanupLock();
        process.exit(0);
      }
    }, 60_000);
    if (typeof idleRestartTimer.unref === 'function') idleRestartTimer.unref();
    ownedResources.register('idle-restart-timer', () => clearInterval(idleRestartTimer));
  }
  const burstIdleExitMs = Number(process.env.AEGIS_BURST_IDLE_EXIT_MS || 0);
  if (Number.isFinite(burstIdleExitMs) && burstIdleExitMs > 0) {
    console.log(`aegis-node: cloud burst idle self-exit enabled (${burstIdleExitMs}ms)`);
    const burstIdleTimer = setInterval(() => {
      if (shouldBurstIdleExit({
        activeRuns: activeRunsCount + activeAcpRuns.size,
        idleMs: Date.now() - lastRunEndedAt,
        maxIdleMs: burstIdleExitMs,
      })) {
        console.log(`aegis-node: burst node idle >= ${burstIdleExitMs}ms, exiting cleanly for auto_destroy`);
        gracefulShutdown('burst_idle_exit');
      }
    }, 30_000);
    if (typeof burstIdleTimer.unref === 'function') burstIdleTimer.unref();
    ownedResources.register('burst-idle-exit-timer', () => clearInterval(burstIdleTimer));
  }
  // WS1: Label-gated orphan Docker container reaper (startup + every 2m) and
  // 2-level worktree garbage collector (every 15m). Only touches containers
  // carrying BOTH aegis.managed=true AND aegis.node_id=<thisNodeId>.
  const runContainerReap = async (phase) => {
    try {
      const res = await reapOrphanContainers({
        nodeId: argv['node-id'],
        activeRunIds,
        activeWarmNames: warmPool?.activeNames?.() ?? [],
        runDockerCapture,
      });
      if (res.reaped.length > 0) {
        reapedContainersTotal += res.reaped.length;
        console.warn(`aegis-node: [${phase}] reaped ${res.reaped.length} orphan/expired container(s): ${res.reaped.map((r) => `${r.name}(${r.reason})`).join(', ')}`);
      }
      if (res.errors.length > 0) {
        console.warn(`aegis-node: [${phase}] container reaper error(s):`, res.errors.map((e) => e.error).join('; '));
      }
    } catch (err) {
      console.warn(`aegis-node: [${phase}] container reaper failed:`, err?.message ?? err);
    }
  };
  if (process.env.AEGIS_DISABLE_CONTAINER_REAPER !== '1' && !microVMDirect) {
    void runContainerReap('startup');
    const reaperTimer = setInterval(() => void runContainerReap('periodic'), DEFAULT_REAPER_INTERVAL_MS);
    if (typeof reaperTimer.unref === 'function') reaperTimer.unref();
    ownedResources.register('container-reaper-timer', () => clearInterval(reaperTimer));
  }
  const hostWorkspaceRoot = String(argv['workspace-mount'] || '').split(':')[0] || '';
  if (hostWorkspaceRoot && process.env.AEGIS_DISABLE_WORKTREE_GC !== '1') {
    const wtRoot = join(dirname(hostWorkspaceRoot), '.aegis-worktrees');
    const runWorktreeGC = async () => {
      try {
        const res = await pruneWorkspaceWorktrees({
          worktreeRoot: wtRoot,
          maxBytes: worktreeMaxBytes,
          activeKeys: [...activeRunIds],
          repoDir: hostWorkspaceRoot,
          runGit: async (gitArgs) => {
            const { execFile } = await import('node:child_process');
            return await new Promise((resolve) => {
              execFile('git', gitArgs, { timeout: 30_000 }, (err) => resolve({ ok: !err, error: err?.message }));
            });
          },
        });
        if (res.removed.length > 0) {
          console.log(`aegis-node: worktree GC pruned ${res.removed.length} stale worktree(s) (gitPruned=${res.gitPruned})`);
        }
      } catch (err) {
        console.warn('aegis-node: worktree GC failed:', err?.message ?? err);
      }
    };
    const wtGcTimer = setInterval(() => void runWorktreeGC(), DEFAULT_WORKTREE_GC_INTERVAL_MS);
    if (typeof wtGcTimer.unref === 'function') wtGcTimer.unref();
    ownedResources.register('worktree-gc-timer', () => clearInterval(wtGcTimer));
  }
  process.on('uncaughtException', (err) => {
    breadcrumbs.add('crash', err?.message ?? String(err));
    console.error('aegis-node: uncaughtException breadcrumbs:', JSON.stringify(breadcrumbs.snapshot()));
    process.exit(1);
  });
  const defaultNodeEngine = process.env.AEGIS_ENGINE || '';
  const initialModels = defaultNodeEngine === 'claude'
    ? [
        { id: 'sonnet', name: 'Sonnet (default)' },
        { id: 'opus', name: 'Opus' },
        { id: 'haiku', name: 'Haiku' },
      ]
    : [];
  const initialDefaultModel = process.env.AEGIS_ACP_MODEL || process.env.AEGIS_MODEL || (defaultNodeEngine === 'claude' ? 'sonnet' : '');

  let pendingIdentityPatch = null;
  const identityPass = createCoalescedPass(async () => {
    if (pendingIdentityPatch && tunnel?.updateIdentity) {
      const patch = pendingIdentityPatch;
      pendingIdentityPatch = null;
      tunnel.updateIdentity(patch);
    }
  });

  const nodeCapacity = { maxConcurrency: nodeSizing.maxConcurrency, weight: nodeSizing.weight };
  const adaptiveConcurrency = createAdaptiveConcurrencyController({
    maxConcurrency: nodeCapacity.maxConcurrency,
    enabled: process.env.AEGIS_ADAPTIVE_CONCURRENCY !== '0',
  });
  tunnel = createTunnel({
    url: argv['gateway-url'],
    nodeId: argv['node-id'],
    nodeToken,
    tls: tunnelTLSFromEnv(),
    labels: runnerLabels,
    maxConcurrency: nodeCapacity.maxConcurrency,
    weight: nodeCapacity.weight,
    models: initialModels,
    defaultModel: initialDefaultModel,
    getMachineMetrics: () => {
      const m = sampleMachineMetrics({ diskPath: hostWorkspaceRoot || process.cwd(), readDarwinVmStat });
      acpPool.evictUnderPressure(m.ramUsedPct);
      return {
        cpu_pct: m.load1m,
        ram_used_pct: m.ramUsedPct,
        disk_free_bytes: m.diskFreeBytes,
        reaped_containers_total: reapedContainersTotal,
        active_runs: activeRunsCount,
      };
    },
    onEvent: (e) => {
      if (e.kind === 'error') {
        console.warn('aegis-node: tunnel:', e.error);
      } else if (e.kind === 'open') {
        console.log('aegis-node: tunnel open');
      }
    },
    onEnvelope: (envelope) => {
      const tagged = attachTransportMarker(envelope, 'ws');
      eventBackpressure.push(JSON.stringify(tagged));
      void ackBatcher.ack({ subject: tagged.subject, event_id: tagged.event_id });
      // Persist to local ring buffer FIRST (offline survival, §11.1.4).
      Promise.resolve(buffer).then((b) => b?.append?.(tagged)).catch(() => {});
      // Forward to NATS for the rest of the cluster.
      for (const raw of eventBackpressure.drain()) {
        try {
          const item = JSON.parse(raw);
          outbox.send(item.subject, raw);
        } catch { /* ignore */ }
      }
    },
  });
  // F17-Δ3: discover selectable models automatically for ACP nodes via a
  // short-lived `session/new` probe in a temp dir, then advertise them over
  // the tunnel identity frame so the Admin Console populates its dropdown.
  if (defaultNodeEngine === 'acp') {
    const acpPreset = resolveACPPreset(process.env.AEGIS_ACP_PRESET || '');
    const probeCmd = process.env.AEGIS_ACP_COMMAND || acpPreset?.command || 'claude-code-acp';
    const probeArgs = acpPreset?.args ? [...acpPreset.args] : [];
    const rawProbeEnv = {
      ...process.env,
      ...(acpPreset?.defaultEnv ?? {}),
      ...(acpPreset?.id === 'opencode' ? buildOpenCodeConfigEnv({ readonly: false }) : {}),
    };
    const probeEnv = acpPreset?.id === 'antigravity'
      ? scrubAgyEnvironment(rawProbeEnv, { inherited: process.env }).env
      : rawProbeEnv;
    const probeDir = mkdtempSync(join(process.env.TMPDIR || tmpdir(), 'aegis-acp-probe-'));
    checkACPAgentCached({ command: probeCmd, args: probeArgs, env: probeEnv, cwd: probeDir, listModels: true, timeoutMs: 20_000 })
      .then((res) => {
        if (res.ok && res.agentInfo?.version) {
          const ver = res.agentInfo.version;
          const eng = acpPreset?.id || probeCmd;
          if (isBlockedRuntimeVersion(eng, ver)) {
            console.warn(`aegis-node: BLOCKED ${eng} version ${ver} (see provider-runtime-blocklist.json)`);
          }
          const min = meetsMinimumRuntimeVersion(eng, ver);
          if (!min.ok && min.minimum) {
            console.warn(`aegis-node: ${eng} version ${ver} below minimum ${min.minimum}`);
          }
          const latest = process.env.AEGIS_LATEST_CLI_VERSION;
          if (latest) {
            const upd = checkCliUpdateAvailable({ engine: eng, currentVersion: ver, latestVersion: latest });
            if (upd.updateAvailable) {
              console.log(`aegis-node: CLI update available for ${eng}: ${ver} -> ${latest}`);
            }
          }
        }
        if (res.ok && Array.isArray(res.models) && res.models.length > 0) {
          const def = process.env.AEGIS_ACP_MODEL || res.defaultModel || '';
          console.log(`aegis-node: discovered ${res.models.length} ACP model(s) from ${probeCmd} (default=${def || '—'})`);
          pendingIdentityPatch = { models: res.models, defaultModel: def };
          void identityPass.trigger();
        } else if (res.ok) {
          console.warn(`aegis-node: ACP probe succeeded for ${probeCmd} but returned 0 models`);
        } else {
          console.warn(`aegis-node: ACP model discovery skipped (${res.error})`);
        }
      })
      .catch((err) => {
        console.warn('aegis-node: ACP model discovery failed:', err?.message ?? err);
      });
  }
  // Discover selectable models from `agy models` (tab-separated "<id>\t<name>").
  if (defaultNodeEngine === 'agy') {
    import('node:child_process')
      .then(({ execFile }) => {
        execFile('agy', ['models'], { timeout: 15_000, windowsHide: true }, (err, stdout) => {
          if (err) {
            console.warn('aegis-node: agy model discovery skipped:', err?.message ?? err);
            return;
          }
          const models = [];
          const seen = new Set();
          for (const rawLine of String(stdout ?? '').split(/\r?\n/)) {
            const line = rawLine.trim();
            if (!line || /^fetching\b/i.test(line)) continue;
            const [idRaw, ...rest] = line.split('\t');
            const id = (idRaw || '').trim();
            const name = rest.join(' ').trim() || id;
            if (!id || seen.has(id) || !/^[A-Za-z0-9][A-Za-z0-9._:/@+-]{0,127}$/.test(id)) continue;
            seen.add(id);
            models.push({ id, name });
          }
          if (models.length > 0) {
            const def = process.env.AEGIS_MODEL || models[0].id;
            console.log(`aegis-node: discovered ${models.length} agy model(s) (default=${def})`);
            tunnel.updateIdentity({ models, defaultModel: def });
          }
        });
      })
      .catch((err) => {
        console.warn('aegis-node: agy model discovery failed:', err?.message ?? err);
      });
  }
  try {
    nats = await connectNatsWithRetry({
      url: argv['nats-url'],
      nodeId: argv['node-id'],
      name: `aegis-node-${argv['node-id']}`,
      onSteer: async (_subject, payload) => {
        let msg;
        try { msg = JSON.parse(payload.toString()); } catch { return; }
        const child = activeAcpRuns.get(msg?.run_id);
        if (!child || !child.supportsSteering?.()) return;
        await child.steer(String(msg.text ?? ''));
        console.log(`aegis-node: steered active ACP run ${msg.run_id}`);
      },
      onCancel: (runId) => {
        const outcome = runCancels.cancel(runId);
        if (outcome === 'stopping') console.log(`aegis-node: cancelling run ${runId}`);
      },
      onInterrupt: async (runId) => {
        const outcome = await runCancels.interrupt(runId);
        if (outcome !== 'unknown') console.log(`aegis-node: interrupt run ${runId}: ${outcome}`);
        return outcome;
      },
      onMessage: async (subject, payload, { nc, reply }) => {
        // Subject MUST be aegis.v1.<ws>.run.<node_id>.<run_id>.dispatch
        // (F1 D1 schema: aegis.v1.<ws>.<domain>.<node_id>.<run_id>.<type>).
        const match = /^aegis\.v1\.[a-z0-9_-]+\.run\.([a-zA-Z0-9_-]+)\.[a-zA-Z0-9_-]+\.dispatch$/.exec(subject);
        if (!match) return;
        if (match[1] !== argv['node-id']) return;
        if (!lifecycle.canAccept()) {
          console.warn('aegis-node: dropping dispatch (draining/stopped) subject=' + subject);
          refuseDispatch({ nc, reply, reason: 'draining' });
          return;
        }
        if (!shouldSpawn(active)) {
          console.warn('aegis-node: dropping dispatch (standby) subject=' + subject);
          refuseDispatch({ nc, reply, reason: 'standby' });
          return;
        }
        const liveMetrics = sampleMachineMetrics({ diskPath: hostWorkspaceRoot || process.cwd(), readDarwinVmStat });
        const bp = evaluateDispatchBackpressure({
          activeRuns: activeRunsCount + activeAcpRuns.size,
          maxConcurrency: nodeCapacity.maxConcurrency,
          effectiveCap: adaptiveConcurrency.sample(liveMetrics),
          metrics: liveMetrics,
        });
        if (bp.refuse) {
          console.warn(`aegis-node: refusing dispatch (${bp.reason}) subject=${subject}`);
          refuseDispatch({ nc, reply, reason: bp.reason });
          return;
        }
        const d = JSON.parse(payload.toString());
        const { workspace_id, run_id } = d;
        if (reply && !(await claimDispatch({ nc, reply }))) {
          console.warn(`aegis-node: not starting run ${run_id}: the gateway stopped waiting for this node`);
          return;
        }
        const runCancel = runCancels.begin(run_id);
        if (d.context?.policy_flags && typeof d.context.policy_flags === 'object') {
          livePolicyFlags = mergeLivePolicyFlags(livePolicyFlags, d.context.policy_flags);
        }
        // F20 self-improvement runs: render the follow-up prompt from claimed
        // failures + guidance (data only, escaped). No apply/merge path exists.
        const contextKind = d.context?.kind || '';
        // The gateway sends the rendered prompt, evidence included; rebuild it
        // only for a dispatch that carries the parts instead.
        const basePrompt = contextKind === 'self_improvement' && !d.prompt
          ? buildSelfImprovePrompt({
              failures: d.context.failures || [],
              guidance: d.context.guidance || '',
              target: d.context.target || 'definition',
              proposalID: d.context.proposal_id || '',
            })
          : d.prompt || '';
        const engine = d.engine || process.env.AEGIS_ENGINE || 'claude';
        const compactContext = d.context?.compact_context === true;
        let prompt = basePrompt;
        if (Array.isArray(d.context?.previous_messages) && d.context.previous_messages.length > 0) {
          const handoff = buildHandoffPacket({
            fromEngine: d.context?.from_engine,
            toEngine: engine,
            sessionId: d.session_id,
            messages: d.context.previous_messages,
            workSteps: d.context?.work_steps,
            failedAttempts: d.context?.failed_attempts,
            instructions: d.context?.handoff_instructions,
            references: d.context?.references,
            compactMode: compactContext,
          });
          if (handoff.text) prompt = appendDynamicSection(prompt, handoff.text);
        } else if (typeof d.context?.handoff === 'string' && d.context.handoff.trim()) {
          const handoff = buildHandoffPacket({
            toEngine: engine,
            sessionId: d.session_id,
            failedAttempts: d.context?.failed_attempts,
            instructions: d.context.handoff,
            compactMode: compactContext,
          });
          if (handoff.text) prompt = appendDynamicSection(prompt, handoff.text);
        }
        const taskId = d.task_id || ('tsk_' + makeUlid());
        const tenantId = d.tenant_id || 'tnt_default';
        const nodeId = argv['node-id'];
        // F17 §8.1: per-run selectors + W13-W14 runtime controls. Read only
        // from the dispatch payload — process.env is NEVER mutated, because
        // several runs execute concurrently on one node.
        const model = d.model || '';
        const reasoningLevel = d.reasoning_level || '';
        // F20-F1: self-improvement runs MUST traverse the egress broker
        // boundary regardless of what the dispatch payload says.
        const egressBroker = d.egress_broker === true || contextKind === 'self_improvement';
        const workloadToken = d.workload_token || '';
        const rawIsolation = d.isolation || '';
        // F18 B8: ephemeral practice DB URL for benchmark trials. In W14 broker
        // mode the container never receives raw DB credentials directly.
        const practiceDBURL = !egressBroker
          ? (d.AEGIS_PRACTICE_DB_URL || d.context?.AEGIS_PRACTICE_DB_URL || d.context?.aegis_practice_db_url || '')
          : '';
        // What this run will ACTUALLY do. The interceptor table declares
        // CAPABILITY (interceptors/select.mjs, mirrored in
        // docs/architecture/interceptor-matrix.md); the plan is EXECUTION.
        // Until this existed the daemon never consulted the table at all and
        // ran the wrapper for every engine, so the matrix claimed hook for
        // claude and proxy for codex while the wire did neither - green table,
        // passing test, opposite behaviour. When the declared strategy is not
        // deployed the plan says so LOUDLY instead of degrading in silence.
        const plan = planDispatch(engine);
        if (plan.fallback) {
          console.warn(`aegis-node: ${plan.note}`);
        }
        // Every event passes through here, so this is the one place that has to
        // be right. Secrets are scrubbed from the OUTBOUND record: what an agent
        // says and does is forwarded into NATS, SSE and the append-only audit
        // ledger (never deleted, arch §15.2), so a credential printed by the
        // agent would otherwise be written to permanent storage (arch §11.2.2).
        // The set is the union of what this run forwards and every
        // credential-looking variable the node itself holds.
        // Include the per-run workload token so it can never leak through
        // stdout into NATS/audit (W14).
        const secrets = collectSecrets({ ...process.env, ...pickEngineEnv(engine), AEGIS_WORKLOAD_TOKEN: workloadToken, AEGIS_RUN_TOKEN: d.run_token || '' });
        const scrub = createSecretScrubber(secrets);
        const streamScrub = createStreamScrubber(secrets);
        const replay = replayOf(d, scrub);
        const sessionHere = !replay || sessionIsHere({ baseDir: sessionsRoot, sessionId: d.session_id, lastRunId: d.context?.session_last_run });
        let streaming = null; // the last event of a text that arrives in pieces
        let seq = 0;
        const subagentTracker = createSubagentTracker(run_id);
        let ended = false;
        const emitEnv = (rawType, extra = {}, { fromEngine = false } = {}) => {
          let type = rawType;
          if (type === 'completed' || type === 'failed' || type === 'cancelled') {
            // Engines report a stopped process as an exit or an error. This is
            // the one place every engine passes through, so the outcome of a
            // cancelled run is decided here and emitted once.
            if (runCancel.cancelled) {
              if (ended) return;
              type = 'cancelled';
              extra = { ...extra, status: 'CANCELLED' };
            } else if (runCancel.interrupted) {
              // A process ended by SIGINT looks like exit 0: never a success.
              if (ended) return;
              type = 'failed';
              extra = { ...extra, status: 'FAILED', error: 'interrupted' };
            }
            ended = true;
            runCancel.end();
            void disposeHarness();
          }
          const field = fromEngine ? streamedField(type, extra) : '';
          if (streaming?.type !== type || streaming.field !== field) flushStream();
          if (field) {
            streaming = { type, field, extra };
            const text = streamScrub.push(extra[field]);
            if (!text && extra[field]) return;
            extra = { ...extra, [field]: text };
          }
          send(type, extra, fromEngine);
        };
        const flushStream = () => {
          if (!streaming) return;
          const { type, field, extra } = streaming;
          streaming = null;
          const rest = streamScrub.flush();
          if (rest) send(type, { ...extra, [field]: rest }, true);
        };
        const send = (type, extra, fromEngine) => {
          seq += 1;
          let payload = scrubDeep(extra, scrub, fromEngine ? undefined : DAEMON_FIELDS);
          // Scrubbed first: half a secret would not be recognised.
          if ((type === 'run.tool.result' || payload?.kind === 'tool_status') && typeof payload.output === 'string') payload = { ...payload, output: clipOutput(payload.output) };
          if (type === 'failed' && payload?.error && !payload.diagnostic) {
            payload = { ...payload, diagnostic: classifyProviderError(payload.error) };
          }
          const evSubject = `aegis.v1.${workspace_id}.run.${nodeId}.${run_id}.${type}`;
          const lanePriority = timelineLanePriority(type);
          answer?.add(type, payload);
          const envelope = runEnvelope({
            schema_version: '1.0',
            seq,
            lane_priority: lanePriority,
            occurred_at: new Date().toISOString(),
            tenant_id: tenantId,
            workspace_id,
            task_id: taskId,
            run_id,
            node_id: nodeId,
            engine,
            ...(model ? { model } : {}),
            type,
            event_id: 'evt_' + makeUlid(),
          }, payload);
          eventBackpressure.push(JSON.stringify(envelope));
          for (const raw of eventBackpressure.drain()) outbox.send(evSubject, raw);
        };

        let runCwd = process.cwd();
        let verify = null;
        let answer = null; // kept only where findings can be checked
        let harnessRepo = '';
        // What the daemon vouches for at the end of a run.
        const harnessResults = async () => {
          flushStream();
          const verified = verify ? await verify() : null;
          const evidence = answer ? await checkFindings({ repo: harnessRepo, answer: answer.text() }) : null;
          return { ...(verified ? { harness_verify: verified } : {}), ...(evidence ? { harness_evidence: evidence } : {}) };
        };
        let disposeHarness = async () => {};
        const recordRunStep = (kind, summary, detail) => {
          if (!d.session_id) return;
          try {
            appendWorkStep({
              baseDir: sessionsRoot,
              aegisSessionId: d.session_id,
              engine,
              turnId: d.turn_id || run_id,
              kind,
              summary,
              detail,
            });
          } catch { /* best effort */ }
        };

        let replayed = false;
        const noteReplay = (why) => {
          if (replayed) return;
          replayed = true;
          emitEnv('run.note', { kind: 'session_replay', detail: `${why}; the agent got a replay of the recorded history (${replay.length} characters)` });
        };

        // agy + engines not in the Linux image (MacOS binary) -> host CLI;
        // claude/codex ship in the worker image v2.0 -> container (arch §15.3).
        // Placement comes from the canonical matrix (engine_matrix.mjs), so
        // adding an engine updates one table instead of hunting for switches.
        const onAgentEvent = (e) => {
          const kind = e.kind === 'raw_stdout' ? 'stdout' : e.kind;
          if (kind === 'stdout' || kind === 'turn_event') {
            const ev = e.event ?? (e.line ? { line: e.line } : {});
            const evType = engineEventType(ev);
            if (ev?.kind === 'subagent_update') {
              const sid = sanitizeSubagentId(ev.session_id || ev.detail || 'child');
              if (ev.status === 'completed' || ev.status === 'failed') subagentTracker.finishBackground(sid);
              else subagentTracker.startBackground(sid);
            }
            if (ev?.usage) {
              subagentTracker.recordUsage(ev.session_id || 'main', ev.usage);
            }
            if (evType === 'run.tool.invoked') {
              recordRunStep('tool_use', ev.tool_name || ev.tool || 'tool', ev.command || ev.args_digest);
            }
            emitEnv(evType, ev, { fromEngine: true });
          } else if (kind === 'eof') {
            if (e.usage) {
              subagentTracker.recordUsage('main', e.usage);
            }
            const defer = shouldDeferDoneForSubagent({
              engine,
              activeBackgroundCount: subagentTracker.activeBackgroundIds().length,
            });
            const rollup = subagentTracker.rollup();
            if (defer.defer) {
              emitEnv('run.note', {
                kind: 'subagent_rollup',
                detail: `completed with ${subagentTracker.activeBackgroundIds().length} background subagent(s) tracked`,
                subagent_rollup: rollup,
              });
            }
            const eof = classifyHostEof({
              code: e.code ?? 0,
              error: e.error || '',
              cancelled: runCancel.cancelled || runCancel.interrupted,
            });
            recordRunStep(eof.type, `exit=${eof.exitCode}`, JSON.stringify(rollup));
            if (eof.recordSuccess) runtimeBreaker.recordSuccess();
            const said = eof.type === 'failed' ? lastErrorLines(e.stderrTail) : '';
            const provider = said ? diagnoseProviderOutput(said) : null;
            const outOfQuota = provider?.category === 'quota';
            // A used-up limit says nothing about this node.
            if (eof.recordFailure && !outOfQuota) runtimeBreaker.recordFailure();
            lastRunEndedAt = Date.now();
            const basePayload = {
              status: eof.status,
              exit_code: eof.exitCode,
              ...(eof.error ? { error: outOfQuota ? `${eof.error}: ${scrub(said)}` : eof.error } : {}),
              ...(outOfQuota ? { diagnostic: provider } : {}),
              ...(e.usage ? { usage: e.usage } : {}),
              ...(rollup.inputTokens > 0 || rollup.outputTokens > 0 || Object.keys(rollup.bySubagent).length > 0 ? { subagent_rollup: rollup } : {}),
            };
            if (eof.type === 'completed' && (verify || answer)) {
              // Run harness verify off the synchronous event-loop turn so NATS
              // heartbeats, cancel/steer, and sibling runs remain responsive.
              activeRunsCount += 1;
              void (async () => {
                try {
                  emitEnv(eof.type, { ...basePayload, ...await harnessResults() });
                  console.log(`aegis-node: run ${run_id} ${eof.type} (engine=${engine}, exit=${eof.exitCode}, seq=${seq})`);
                } finally {
                  activeRunsCount = Math.max(0, activeRunsCount - 1);
                }
              })();
            } else {
              emitEnv(eof.type, basePayload);
              console.log(`aegis-node: run ${run_id} ${eof.type} (engine=${engine}, exit=${eof.exitCode}, seq=${seq})`);
            }
          } else if (kind === 'failed' || kind === 'error') {
            recordRunStep('failed', e.error || 'failed');
            // Only the API and ACP engines get here with an error of the provider.
            const provider = e.error ? diagnoseProviderOutput(e.error) : null;
            if (kind === 'error' && !runCancel.cancelled && provider?.category !== 'quota') runtimeBreaker.recordFailure();
            lastRunEndedAt = Date.now();
            emitEnv('failed', { status: 'FAILED', error: e.error || '', ...(provider ? { diagnostic: provider } : {}) });
          }
        };
        // Container runs decide their terminal event AFTER the process exits,
        // because only then can an infrastructure fault be told apart from an
        // agent fault (run_recovery.mjs). Emitting "completed" on stdout close,
        // as the host/API paths do, would report a killed container as success.
        let sawStopTurn = false;
        let sawDelta = false;
        const runProfile = d.profile || process.env.AEGIS_PROFILE || '';
        const toolBudget = resolveEffectiveToolBudget({
          dispatchMaxToolCalls: d.max_tool_calls,
          envMaxToolCalls: process.env.AEGIS_MAX_TOOL_CALLS,
          profile: runProfile,
        });
        const budgetTracker = createToolBudgetTracker(toolBudget);
        const containerLoopGuard = createLoopGuard({ maxToolFailures: 5, maxRepeatedSteps: 8, cycleLen: 3 });
        let containerToolCalls = 0;
        let loopGuardTripped = false;
        let quotaWatch = createQuotaWatch(engine);
        const onAgentStreamEvent = (e) => {
          if (e.kind === 'raw_stdout' && typeof e.line === 'string') quotaWatch.line(e.line);
          if (e.kind === 'raw_stdout' && engine === 'claude' && typeof e.line === 'string') {
            const parsed = parseClaudeStreamLine(e.line, scrub);
            if (parsed !== null) {
              for (const item of parsed) {
                if (item.kind === 'tool_use') {
                  containerToolCalls += 1;
                  const inputStr = String(item.input ?? '');
                  emitEnv('run.tool.invoked', { engine, tool: item.tool, input: item.input });
                  if (!loopGuardTripped) {
                    const lg = containerLoopGuard.recordTool({ key: `${item.tool}:${inputStr.slice(0, 160)}` });
                    const tb = budgetTracker.record();
                    if (tb.action === 'soft_warn' || tb.action === 'wind_down') {
                      emitEnv('run.note', { kind: tb.action === 'soft_warn' ? 'budget_warning' : 'budget_wind_down', engine, detail: tb.detail, tool_calls: containerToolCalls });
                    }
                    if (lg.tripped || tb.action === 'hard_kill') {
                      loopGuardTripped = true;
                      const reason = lg.tripped ? lg.reason : tb.detail;
                      console.warn(`aegis-node: loop guard tripped for ${run_id}: ${reason}`);
                      emitEnv('run.note', { kind: 'loop_guard', engine, detail: reason, tool_calls: containerToolCalls });
                      runCancels.cancel(run_id);
                    }
                  }
                } else if (item.kind === 'tool_result') {
                  emitEnv('run.tool.result', { engine, output: item.output, is_error: item.is_error });
                } else if (item.kind === 'delta') {
                  sawDelta = true;
                  emitEnv('run.output.delta', { engine, text: item.text });
                } else if (item.kind === 'note') {
                  emitEnv('run.note', {
                    engine,
                    detail: item.detail,
                    ...(item.cost_usd !== undefined ? { cost_usd: item.cost_usd } : {}),
                    ...(item.duration_ms !== undefined ? { duration_ms: item.duration_ms } : {}),
                    ...(item.num_turns !== undefined ? { num_turns: item.num_turns } : {}),
                    ...(item.prompt_tokens !== undefined ? { prompt_tokens: item.prompt_tokens } : {}),
                  });
                } else if (item.kind === 'result_text' && !sawStopTurn && !sawDelta) {
                  emitEnv('stdout', {
                    engine,
                    direction: 'response',
                    messages: [{ role: 'assistant', content: item.text }],
                  });
                }
              }
              return;
            }
          }
          const kind = e.kind === 'raw_stdout' ? 'stdout' : e.kind;
          if (kind === 'stdout' || kind === 'turn_event') {
            if (e.kind === 'turn_event') sawStopTurn = true;
            emitEnv('stdout', e.event ?? (e.line ? { line: e.line } : {}), { fromEngine: true });
          } else if (kind === 'error') {
            console.warn(`aegis-node: run ${run_id} stream error: ${e.error}`);
          }
        };
        // Gate the dispatch BEFORE any runtime exists. A missing engine binary
        // (host engines) or worker image (container engines) is a configuration
        // error, not a transient condition - spawn anyway and it becomes a run
        // that starts, does nothing useful, and fails confusingly minutes later.
        // Fail fast with a clear run.failed event instead.
        const needsVerifyImage = Array.isArray(d.context?.verify_commands) && d.context.verify_commands.length > 0;
        const preflight = preflightDispatch(engine, {
          env: process.env,
          image: process.env.AEGIS_WORKER_IMAGE || DEFAULT_WORKER_IMAGE,
          verifyImage: needsVerifyImage
            ? (process.env.AEGIS_VERIFY_IMAGE || process.env.AEGIS_WORKER_IMAGE || DEFAULT_WORKER_IMAGE)
            : '',
          imagePresent: dockerImagePresent,
          diskCheckPaths: [tmpdir(), workspaceRoot],
        });
        if (!preflight.ok) {
          emitEnv('failed', { status: 'FAILED', error: preflight.error, preflight: preflight.checks });
          console.warn(`aegis-node: ${preflight.error} (run ${run_id})`);
          return;
        }
        const requestedCwd = typeof d.context?.cwd === 'string' && d.context.cwd.trim()
          ? d.context.cwd.trim()
          : workspaceRoot;
        if (!isPathInsideWorkspace(workspaceRoot, requestedCwd)) {
          const msg = `workspace_sandbox_guard: cwd escapes workspace root: ${requestedCwd}`;
          emitEnv('failed', { status: 'FAILED', error: msg });
          console.warn(`aegis-node: ${msg} (run ${run_id})`);
          return;
        }
        if (engine !== 'mock' && !runtimeBreaker.canAttempt()) {
          const msg = `runtime_circuit_breaker_open: skipping spawn for ${engine} during cooldown`;
          emitEnv('failed', { status: 'FAILED', error: msg });
          console.warn(`aegis-node: ${msg} (run ${run_id})`);
          return;
        }
        // F-learnings Task 9: engine auth probe is a HINT, not a gate - an
        // unknown status must never block dispatch (fail-closed stays with
        // the R8 preflight). Only engines with a probe spec emit an event.
        if (hasAuthProbe(engine)) {
          const probe = await probeAuthStatus(engine, { env: pickEngineEnv(engine) });
          emitEnv('auth_probe', { engine, status: probe.status, detail: probe.detail });
          if (probe.status === 'unauthenticated') {
            console.warn(`aegis-node: engine ${engine} looks unauthenticated (run ${run_id})`);
          }
        }
        // Tool policy for a restricted profile (AO AllowedTools/DisallowedTools).
        // The policy is pushed INTO the engine CLI so the agent's own permission
        // system enforces it - a proxy can be bypassed, the CLI is the last line
        // the agent obeys. Fail-closed: an engine with no verified native
        // mechanism is refused at dispatch, never silently run unrestricted.
        // F20-F1: the dispatch payload's profile wins over the node env.
        // A remote dispatch must not be overridden by process.env.AEGIS_PROFILE.
        const toolProfile = d.profile || process.env.AEGIS_PROFILE || '';
        const toolPolicy = policyForProfile(toolProfile, process.env);
        const toolPlan = toolPolicy ? resolveEnginePolicy(engine, toolPolicy) : { ok: true, args: [] };
        if (!toolPlan.ok) {
          emitEnv('failed', { status: 'FAILED', error: toolPlan.reason, tool_policy: { profile: toolProfile, engine } });
          console.warn(`aegis-node: ${toolPlan.reason} (run ${run_id})`);
          return;
        }
        // A restricted agent must not start an unrestricted one through the
        // gateway, and a brokered sandbox reaches only its broker.
        const gatewayTools = !toolPolicy && !egressBroker ? d : null;
        // F17 §8.1: per-run model/effort selectors are validated BEFORE any
        // runtime exists. An engine with no verified selector fails closed
        // instead of silently dropping the requested model/reasoning level;
        // mock/acp/agy/qodercli reject both selectors.
        let isolation = 'container';
        try {
          isolation = normalizeIsolation(rawIsolation);
        } catch (e) {
          emitEnv('failed', { status: 'FAILED', error: e.message, isolation: rawIsolation });
          console.warn(`aegis-node: ${e.message} (run ${run_id})`);
          return;
        }
        if ((model || reasoningLevel) && engine !== 'acp') {
          try {
            if (model && !supportsModel(engine)) {
              throw new Error(`engine "${engine}" has no verified model selector; refusing model "${model}"`);
            }
            if (reasoningLevel && !supportsEffort(engine)) {
              throw new Error(`engine "${engine}" has no verified reasoning-effort selector; refusing level "${reasoningLevel}"`);
            }
            modelArgs(engine, model);
            effortArgs(engine, reasoningLevel);
          } catch (e) {
            emitEnv('failed', { status: 'FAILED', error: e.message, model, reasoning_level: reasoningLevel });
            console.warn(`aegis-node: ${e.message} (run ${run_id})`);
            return;
          }
        }
        // W13: never downgrade isolation silently. The gateway's PickNodeFor
        // already filters on isolation:<tier>; re-check the node's own labels
        // here so a stale label can never turn gvisor/microvm into plain docker.
        if (!nodeSupportsIsolation(isolation, runnerLabels)) {
          const msg = `E_NO_MATCHING_NODE: node does not advertise isolation:${isolation}; refusing to downgrade to container`;
          emitEnv('failed', { status: 'FAILED', error: msg, isolation });
          console.warn(`aegis-node: ${msg} (run ${run_id})`);
          return;
        }
        // W14: the broker boundary only exists for container-placed engines;
        // host/API paths would use the node's real credential, so fail closed.
        if (egressBroker && !runsInContainer(engine)) {
          const msg = `egress_broker_unsupported: engine "${engine}" is not container-placed and cannot use the broker boundary`;
          emitEnv('failed', { status: 'FAILED', error: msg, egress_broker: true });
          console.warn(`aegis-node: ${msg} (run ${run_id})`);
          return;
        }
        // A factory run works in its own checkout of the repository.
        const workspaceSpec = d.context?.workspace;
        const checkout = engine === 'mock' ? null : await prepareWorkspace({
          mount: argv['workspace-mount'],
          spec: workspaceSpec,
          baseDir: process.env.AEGIS_WORKITEM_DIR,
        });
        if (checkout?.error) {
          emitEnv('failed', { status: 'FAILED', error: checkout.error });
          console.warn(`aegis-node: ${checkout.error} (run ${run_id})`);
          return;
        }
        if (checkout?.note) emitEnv('run.note', { kind: 'workspace', detail: checkout.note });
        const setupCommands = checkout?.dir ? (workspaceSpec.setup_commands ?? []) : [];
        if (setupCommands.length && !runsInContainer(engine)) {
          emitEnv('run.note', { kind: 'workspace', detail: `setupCommands skipped: engine ${engine} runs on the host` });
        }
        runCwd = checkout?.dir && !d.context?.cwd ? checkout.dir : requestedCwd;
        if (checkout?.harness && runCwd === checkout.dir) {
          answer = createAnswer();
          harnessRepo = checkout.harness;
        }
        const nodeDecisionClient = createNodeDecisionClient({
          nats,
          workspaceId: workspace_id,
          runId: run_id,
        });
        // Set up before the agent starts: afterwards its checkout, and the
        // configuration in it, are its own.
        if (wantsVerify(d.context?.verify)) {
          const failed = (err) => ({ passed: false, exit_code: 1, output_tail: `verify_failed: ${err?.message ?? err}` });
          const own = Boolean(checkout?.harness) && runCwd === checkout.dir;
          let harness;
          let setupError;
          try {
            harness = own ? { repo: checkout.harness } : await temporaryHarness(runCwd);
            if (harness.dispose) disposeHarness = harness.dispose;
          } catch (err) {
            setupError = err;
          }
          verify = async () => {
            if (setupError) return failed(setupError);
            let slot = null;
            try {
              slot = await verifySemaphore.acquire({ signal: runCancel.signal });
              if (slot.waitedMs > 50) {
                emitEnv('run.note', {
                  kind: 'verify_queue',
                  waited_ms: slot.waitedMs,
                  active: slot.active,
                  queued: slot.queued,
                  detail: `Waited ${slot.waitedMs}ms for verify container slot (active=${slot.active})`,
                });
              }
              const vres = await runHarnessVerify({
                repo: harness.repo, dir: runCwd, spec: d.context.verify, isolation,
                image: process.env.AEGIS_VERIFY_IMAGE || process.env.AEGIS_WORKER_IMAGE || DEFAULT_WORKER_IMAGE,
                // Beside the checkout, which is known to be mountable.
                ...(own ? { tmp: dirname(checkout.harness) } : {}),
              });
              if (vres && vres.passed === false && nodeDecisionClient.enabled) {
                const triaged = await triageVerifyFailureResult({
                  result: vres,
                  command: Array.isArray(d.context?.verify?.commands) ? d.context.verify.commands.join(' && ') : 'harness.verify',
                  decisionClient: nodeDecisionClient,
                });
                if (triaged?.decision_triage) {
                  emitEnv('run.note', {
                    kind: 'decision2',
                    op: 'node_triage_failure',
                    category: triaged.decision_triage.category,
                    confidence: triaged.decision_triage.confidence,
                    detail: `Verify triage: ${triaged.decision_triage.category} (conf=${triaged.decision_triage.confidence.toFixed(2)}) — ${triaged.decision_triage.hint}`,
                  });
                }
                return triaged;
              }
              return vres;
            } catch (err) {
              return failed(err);
            } finally {
              slot?.release?.();
            }
          };
        }
        // Pre-Dispatch Context Slicer (engine-agnostic: ACP, Claude, Codex, OpenCode, AGY, DeepSeek).
        if (engine !== 'mock' && nodeDecisionClient.enabled && runCwd) {
          try {
            const sliced = await sliceRelevantContext({
              cwd: runCwd,
              prompt,
              decisionClient: nodeDecisionClient,
              compactMode: compactContext,
            });
            if (sliced.sliced) {
              prompt = sliced.prompt;
              emitEnv('run.note', {
                kind: 'decision2',
                op: 'node_rank_candidates',
                files: sliced.files,
                detail: `Context slicer ranked Top ${sliced.files.length} files (${sliced.files.join(', ')})`,
              });
            }
          } catch {
            // Fail-open: keep original prompt unmodified.
          }
        }
        // Last point before anything is started for this run.
        if (runCancel.cancelled) {
          emitEnv('cancelled');
          console.log(`aegis-node: run ${run_id} cancelled before start`);
          return;
        }
        // F-learnings Task 10: the mock engine is the keyless test path -
        // deterministic scripted events through the SAME onAgentEvent contract
        // the real engines use, so integration tests exercise the dispatch
        // pipeline without API keys. Reachable only when a dispatch
        // explicitly asks for engine=mock.
        if (engine === 'mock') {
          console.log(`aegis-node: run ${run_id} engine=mock (keyless test path)`);
          if (!sessionHere) noteReplay('the session is not on this node');
          runMockEngine(sessionHere ? prompt : withReplay(replay, prompt), onAgentEvent, { sessionId: d.session_id });
          return;
        }
        // F-learnings Task 11 production: ACP wire engine - one JSON-RPC
        // integration replacing per-engine CLI parsing (session/update
        // chunks -> run.output.delta; stopReason -> terminal).
        // F17-Δ4 #1: per-run isolated TMPDIR + free-disk guard for local runs.
        const acquireRunTemp = () => {
          try {
            return createRunTemp({ prefix: `run-${run_id.slice(0, 12)}-` });
          } catch (err) {
            emitEnv('failed', { status: 'FAILED', error: err?.message ?? String(err) });
            console.warn(`aegis-node: ${err?.message ?? err} (run ${run_id})`);
            return null;
          }
        };
        if (engine === 'acp') {
          const runTmp = acquireRunTemp();
          if (!runTmp) return;
          activeRunsCount += 1;
          const acpPreset = d.acp_preset || d.context?.acp_preset || process.env.AEGIS_ACP_PRESET || '';
          const acpFlavor = d.acp_flavor || d.context?.acp_flavor || process.env.AEGIS_ACP_FLAVOR || '';
          const acpModel = model || d.context?.model || process.env.AEGIS_ACP_MODEL || process.env.AEGIS_MODEL || '';
          const acpEnv = {
            ...buildSafeChildEnv('acp', process.env),
            ...(caBundle && !process.env.NODE_EXTRA_CA_CERTS ? { NODE_EXTRA_CA_CERTS: caBundle } : {}),
            ...(acpPreset === 'opencode' ? buildOpenCodeConfigEnv({ readonly: toolProfile === 'readonly' }) : {}),
            ...runTmp.env,
          };
          const onPermission = createNatsPermissionRequester({
            nats,
            workspaceId: workspace_id,
            runId: run_id,
            nodeId,
            principalId: d.principal_id || '',
            decisionClient: nodeDecisionClient,
            log: (m) => console.warn(m),
            scrub: (v) => scrubDeep(v, scrub),
          });
          const acpMcpServers = [
            ...formatAcpMcpServers(gatewayMcpServer(gatewayTools, { inline: true })),
            ...formatAcpMcpServers(d.context?.mcp_servers).filter((s) => s.name !== 'aegis' || !gatewayMcpServer(gatewayTools)),
          ];
          if (acpMcpServers.length > 0) {
            const mcpNames = acpMcpServers.map((s) => s.name).filter(Boolean).sort();
            emitEnv('run.note', { kind: 'mcp', detail: `injected ${mcpNames.length} MCP server(s): ${mcpNames.join(', ')}`, mcp_servers: mcpNames });
          }
          console.log(`aegis-node: run ${run_id} engine=acp (JSON-RPC${acpPreset ? ' preset=' + acpPreset : ''}${acpFlavor ? ' flavor=' + acpFlavor : ''}${acpModel ? ' model=' + acpModel : ''}${acpMcpServers.length ? ' mcp=' + acpMcpServers.length : ''})`);
          const stagingLease = d.session_id
            ? await stagingLeases.acquire(d.session_id, { runId: run_id })
            : null;
          let acpHandle = null;
          acpHandle = runACPAgent(prompt, (e) => {
            onAgentEvent(e);
            if (e.kind === 'eof' || e.kind === 'failed' || e.kind === 'error') {
              activeRunsCount = Math.max(0, activeRunsCount - 1);
              activeAcpRuns.delete(run_id);
              if (acpHandle?.pid) {
                trackedChildPids.delete(acpHandle.pid);
                exitTracker.markExited(acpHandle.pid, e.code ?? (e.kind === 'eof' ? 0 : 1));
              }
            }
          }, {
            cwd: runCwd,
            sessionId: d.session_id || undefined,
            replay,
            sessionStale: !sessionHere,
            onReplay: noteReplay,
            preset: acpPreset || undefined,
            flavor: acpFlavor || undefined,
            model: acpModel || undefined,
            mcpServers: acpMcpServers,
            env: acpEnv,
            skipOversized: true,
            resources: {
              staged_runtime: { cleanup: () => runTmp.cleanup() },
              ...(stagingLease ? { staging_lease: stagingLease } : {}),
            },
            acpPool,
            acpPoolKey: buildAcpPoolKey({ workspaceId: workspace_id, sessionId: d.session_id, preset: acpPreset, flavor: acpFlavor, model: acpModel, toolProfile }),
            onPhaseEvent: (ev) => emitEnv('run.note', { kind: 'phase', ...ev }),
            onPermission,
            decisionClient: nodeDecisionClient,
            decisionStage: d.context?.stage || '',
            decisionTaskSummary: d.context?.work_item_title || String(prompt ?? '').slice(0, 1200),
            onToolHook: (u) => handleHookEventLine(JSON.stringify({ name: 'ACPUpdate', payload: u }), {
              engine, runId: run_id, taskId, workspaceId: workspace_id, emitTurn: () => {},
            }),
          });
          if (acpHandle?.pid) trackedChildPids.add(acpHandle.pid);
          activeAcpRuns.set(run_id, acpHandle);
          runCancel.onStop(() => {
            // Ask first (ACP session/cancel), then stop the process group: an
            // agent that ignores the request must not keep running.
            acpHandle?.cancel?.();
            setTimeout(() => killProcessGroup(acpHandle, 1_000), 3_000);
          });
          runCancel.onInterrupt(() => acpHandle?.cancel?.() ?? false);
          return;
        }
        // DeepSeek V4.1 Flash -> direct OpenAI-compatible chat-completions API.
        if (engine === 'deepseek') {
          console.log(`aegis-node: run ${run_id} engine=deepseek (API)`);
          activeRunsCount += 1;
          const interrupt = new AbortController();
          runCancel.onInterrupt(() => { interrupt.abort(); return true; });
          const spent = { usd: 0 };
          void runTransientWithRetry({
            fn: () => new Promise((resolve, reject) => {
              if (runCancel.cancelled || runCancel.interrupted) {
                reject(new Error('run cancelled'));
                return;
              }
              let emittedOutput = false;
              let settledDs = false;
              void runDeepSeek(prompt, (ev) => {
                if (ev.kind === 'stdout') {
                  emittedOutput = true;
                  onAgentEvent(ev);
                  return;
                }
                if (ev.kind === 'eof') {
                  if (!settledDs) {
                    settledDs = true;
                    onAgentEvent(ev);
                    resolve();
                  }
                  return;
                }
                if (ev.kind === 'error' || ev.kind === 'failed') {
                  const err = new Error(ev.error || 'deepseek_error');
                  if (!emittedOutput && !settledDs) {
                    settledDs = true;
                    reject(err);
                  } else if (!settledDs) {
                    settledDs = true;
                    onAgentEvent(ev);
                    resolve();
                  }
                }
              }, {
                sessionId: d.session_id, model, signal: AbortSignal.any([runCancel.signal, interrupt.signal]),
                replay, sessionStale: !sessionHere, onReplay: noteReplay,
                compactionWindows: d.context?.compaction_windows, spent,
                onSpent: (usd) => emitEnv('run.note', { detail: 'model cost of the summary', cost_usd: usd }),
                onCompact: (c) => emitEnv('run.note', { kind: 'compaction', detail: `the conversation was shortened from about ${c.before_tokens} to ${c.after_tokens} tokens (${c.why})`, ...c }),
              });
            }),
            onRetryUpdate: (u) => {
              emitEnv('run.note', { kind: 'retry', detail: `${u.tag} attempt ${u.attempt}/${u.max_attempts}`, ...u });
            },
          }).catch((err) => {
            onAgentEvent({ kind: 'error', error: err?.message ?? String(err) });
          }).finally(() => {
            activeRunsCount = Math.max(0, activeRunsCount - 1);
          });
          return;
        }
        if (!shouldUseContainer(engine, process.env)) {
          const runTmp = acquireRunTemp();
          if (!runTmp) return;
          activeRunsCount += 1;
          console.log(`aegis-node: run ${run_id} engine=${engine} (${microVMDirect ? 'microVM direct CLI' : 'host CLI'})`);
          const effectiveHostToolArgs = engine === 'claude'
            ? [
                '--output-format', 'stream-json',
                '--verbose',
                ...(!toolPolicy ? ['--permission-mode', 'bypassPermissions'] : []),
                ...toolPlan.args,
              ]
            : toolPlan.args;
          const isClaudeUuidHost = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
          const hostSessionId =
            engine === 'claude' && d.session_id && !isClaudeUuidHost.test(String(d.session_id))
              ? ''
              : (d.session_id || '');
          const start = (text, onEvent, session) => {
            let child = null;
            child = runCodingAgent(engine, text, (e) => {
              if (child?.pid && (e.kind === 'eof' || e.kind === 'error')) {
                trackedChildPids.delete(child.pid);
                exitTracker.markExited(child.pid, e.code ?? (e.kind === 'eof' ? 0 : 1));
              }
              onEvent(e);
            }, {
              cwd: runCwd,
              ...session,
              toolArgs: effectiveHostToolArgs,
              model, reasoningLevel,
              env: {
                ...buildSafeChildEnv(engine, process.env),
                ...(caBundle && !process.env.NODE_EXTRA_CA_CERTS ? { NODE_EXTRA_CA_CERTS: caBundle } : {}),
                ...runTmp.env,
              },
            });
            if (child?.pid) trackedChildPids.add(child.pid);
            return child;
          };
          const host = runWithReplay({
            start, prompt, sessionId: hostSessionId, replay, here: sessionHere, onReplay: noteReplay,
            stopped: () => runCancel.cancelled || runCancel.interrupted,
            onEvent: (e) => {
              onAgentEvent(e);
              if (e.kind === 'eof' || e.kind === 'failed' || e.kind === 'error') {
                activeRunsCount = Math.max(0, activeRunsCount - 1);
                runTmp.cleanup();
              }
            },
          });
          runCancel.onStop(() => host.child?.stop?.());
          runCancel.onInterrupt(() => host.child?.interrupt?.() ?? false);
        } else {
          // W14: resolve the container credential env BEFORE staging/spawning.
          // With egressBroker=true this returns ONLY AEGIS_BROKER_URL +
          // AEGIS_WORKLOAD_TOKEN — no provider API key enters the sandbox; the
          // broker outside injects the real credential after policy/DLP.
          const resolvedEnv = resolveContainerEnv(engine, process.env, {
            egressBroker,
            contextKind,
            brokerUrl: process.env.AEGIS_BROKER_URL || '',
            workloadToken,
          });
          if (!resolvedEnv.ok) {
            emitEnv('failed', { status: 'FAILED', error: resolvedEnv.error, egress_broker: egressBroker });
            console.warn(`aegis-node: ${resolvedEnv.error} (run ${run_id})`);
            return;
          }
          // §15.3: spawn the worker container running agent-run, with the
          // agent sessions volume mounted so the session persists.
          const workDir = mkdtempSync(join(process.env.TMPDIR || tmpdir(), 'aegis-run-'));
          // Re-sync the host Claude config (skills/plugins/MCP) on EVERY
          // dispatch, so an MCP server added on the Mac is picked up by this
          // run. A run is a fresh container + fresh `claude` process, so
          // there is no long-lived Claude Code to "restart" (arch §15.3).
          let claudeConfigMount = process.env.AEGIS_CLAUDE_CONFIG_MOUNT || '';
          try {
            const contextMcp = d.context?.mcp_servers;
            const dispatchMcpAll = {
              ...(contextMcp && typeof contextMcp === 'object' ? contextMcp : {}),
              ...gatewayMcpServer(gatewayTools),
            };
            const dispatchMcp = Object.keys(dispatchMcpAll).length > 0 ? dispatchMcpAll : null;
            if (engine === 'codex') {
              const codexSync = syncCodexStaging({
                log: (m) => console.log(m),
                ...(dispatchMcp ? { extraMcpServers: dispatchMcp } : {}),
              });
              claudeConfigMount = codexSync.mount;
              if (codexSync.mcpServers.length > 0 || codexSync.skillsMounted.length > 0) {
                emitEnv('run.note', {
                  kind: 'mcp',
                  detail: `codex staged (${codexSync.mcpServers.length} MCP: ${codexSync.mcpServers.join(', ') || 'none'}; skills: ${codexSync.skillsMounted.join(', ') || 'none'})`,
                  mcp_servers: codexSync.mcpServers,
                  skills: codexSync.skillsMounted,
                });
              }
            } else {
              // Pass the PLAN, so staging installs the hooks only when the
              // strategy that needs them is the one being run.
              const wsMountSpec = String(argv['workspace-mount'] || '');
              const workspaceReadOnly = wsMountSpec.endsWith(':ro');
              const mcpProfile = resolveMcpProfile({
                mcpProfile: d.context?.mcp_profile,
                profile: d.profile,
                contextKind,
                compactContext: d.context?.compact_context === true,
              });
              const claudeSync = syncClaudeStaging({
                engine,
                plan,
                workspaceReadOnly,
                mcpProfile,
                allowMcpServers: d.context?.allow_mcp_servers,
                log: (m) => console.log(m),
                ...(dispatchMcp ? { extraMcpServers: { ...containerOnlyMcpServers(process.env), ...dispatchMcp } } : {}),
              });
              claudeConfigMount = claudeSync.mount;
              if (claudeSync.mcpServers.length > 0) {
                emitEnv('run.note', {
                  kind: 'mcp',
                  detail: `claude staged (${claudeSync.mcpServers.length} MCP: ${claudeSync.mcpServers.join(', ')})`,
                  mcp_servers: claudeSync.mcpServers,
                });
              }
            }
          } catch (err) {
            console.warn(`aegis-node: ${engine} staging sync failed:`, err?.message ?? err);
          }
          // One attempt = one fresh container. The daemon does NOT reuse a
          // container across attempts, and it passes the SAME session id every
          // time: the session volume plus each engine's resume flag are what
          // let a retry continue the conversation instead of restarting it
          // (arch §15.3). Container names carry the attempt number so a
          // still-terminating container cannot collide with its replacement.
          const policy = retryPolicyFromEnv();
          // The CLI keeps its sessions in the home directory of its container, so
          // none outlives the run that made it.
          if (replay) noteReplay('the session was kept in a container that is gone');
          const runAttempt = async ({ attempt }) => {
            quotaWatch = createQuotaWatch(engine);
            // For Claude inside the worker container, enable stream-json so
            // intermediate tool calls (Read/Grep/Glob) and assistant text
            // stream live into NATS/SSE instead of staying silent until Stop.
            // Place before toolPlan.args so variadic --disallowedTools stays last.
            const effectiveToolArgs = engine === 'claude'
              ? [
                  '--output-format', 'stream-json',
                  '--verbose',
                  // Non-interactive `claude -p` defaults to `default` permission
                  // mode (interactive approval), which denies Edit/Write/Bash when
                  // stdin is ignored. Only bypass prompts for UNRESTRICTED profiles
                  // inside the isolated worker container; restricted profiles
                  // (e.g. readonly) MUST stay off bypass per AO fail-closed invariant.
                  ...(!toolPolicy ? ['--permission-mode', 'bypassPermissions'] : []),
                  ...toolPlan.args,
                ]
              : toolPlan.args;
            // Claude CLI `--resume` requires an RFC 4122 UUID of an existing
            // Claude session; synthetic AEGIS session keys (`sess_*` from F17
            // WorkItem dispatch) fail immediately on turn 0 if passed to --resume.
            const isClaudeUuid = /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i;
            const containerSessionId =
              engine === 'claude' && d.session_id && !isClaudeUuid.test(String(d.session_id))
                ? ''
                : (d.session_id || '');
            const sessionsRoot = process.env.AEGIS_AGENT_SESSIONS || '/var/data/agent_sessions';
            const promptEnvelope = preparePromptEnvelope(withReplay(replay, prompt), {
              hostDir: join(sessionsRoot, 'envelopes'),
              containerDir: '/home/agent/.sessions/envelopes',
              runId: run_id,
              attempt,
            });
            const baseEnv = {
              AEGIS_ENGINE: engine,
              ...promptEnvelope.env,
              AEGIS_SESSION_ID: containerSessionId,
              ...(effectiveToolArgs.length ? { AEGIS_TOOL_ARGS: JSON.stringify(effectiveToolArgs) } : {}),
              // F17 §8.1: per-run selectors; empty means engine default.
              ...(model ? { AEGIS_MODEL: model } : {}),
              ...(reasoningLevel ? { AEGIS_REASONING_LEVEL: reasoningLevel } : {}),
              ...(practiceDBURL ? { AEGIS_PRACTICE_DB_URL: practiceDBURL } : {}),
              ...(process.env[SANDBOX_ENV] === '1' ? { [SANDBOX_ENV]: '1' } : {}),
              // The clone belongs to the node's user, not the container's.
              ...(checkout?.dir ? { GIT_CONFIG_COUNT: '1', GIT_CONFIG_KEY_0: 'safe.directory', GIT_CONFIG_VALUE_0: '*' } : {}),
              ...(setupCommands.length ? { AEGIS_SETUP_COMMANDS: JSON.stringify(setupCommands) } : {}),
              // Hook-originated events (hook strategy) are written to a
              // per-attempt JSONL feed inside the sessions volume, which the
              // daemon tails on the host side (see runAttempt below).
              ...(engine === 'claude' ? { AEGIS_HOOK_EVENTS: '/home/agent/.sessions/hooks/' + run_id + '.a' + attempt + '.ndjson' } : {}),
            };
            // W14: resolvedEnv.env is either the engine allowlist OR (broker
            // mode) just AEGIS_BROKER_URL + AEGIS_WORKLOAD_TOKEN. Never merge
            // pickEngineEnv over it in broker mode.
            const agentEnv = Object.assign(baseEnv, resolvedEnv.env);
            if (gatewayTools?.run_token) agentEnv[RUN_TOKEN_ENV] = gatewayTools.run_token;
            // W13 warm pool: claim a pre-warmed sandbox, run via docker exec,
            // then destroy it completely after the run (never reused). Default
            // AEGIS_SANDBOX_WARM_POOL_SIZE=0 leaves warmPool null -> unchanged
            // fresh-container path.
            let claimed = null;
            let hookTail = null;
            try {
              claimed = isolation === 'container' && warmPool && !checkout?.dir ? await warmPool.claim() : null;
              let child;
              if (claimed) {
                child = await spawnContainer(buildSandboxExecArgs({ name: claimed.name, env: agentEnv }));
              } else {
                if (isolation === 'container' && warmPool) {
                  console.warn(`aegis-node: warm pool empty for ${run_id}; creating fresh container`);
                }
                const agentArgs = buildAgentRunArgs({
                  name: `aegis-${run_id}-a${attempt}`,
                  image: process.env.AEGIS_WORKER_IMAGE || DEFAULT_WORKER_IMAGE,
                  workspaceMount: checkout?.mount ?? argv['workspace-mount'],
                  agentSessionsMount: (process.env.AEGIS_AGENT_SESSIONS || '/var/data/agent_sessions') + ':/home/agent/.sessions',
                  goCacheVolume: resolveAgentGoCacheVolume(process.env),
                  claudeConfigMount,
                  network: 'bridge',
                  isolation,
                  toolProfile,
                  nodeId: argv['node-id'],
                  runId: run_id,
                  expiresAtMs: Date.now() + containerMaxTtlMs,
                  env: agentEnv,
                });
                child = await spawnContainer(agentArgs);
              }
              console.log(`aegis-node: container attempt ${attempt}/${policy.maxAttempts} for ${run_id} engine=${engine} isolation=${isolation}${claimed ? ' sandbox=warm' : ''}`);
              const watched = watchChild(child);
              const containerName = claimed ? claimed.name : `aegis-${run_id}-a${attempt}`;
              runCancel.onStop(async () => {
                const stopped = await stopContainer(containerName, {
                  isAlive: () => child.exitCode === null && child.signalCode === null,
                });
                if (!stopped) console.error(`aegis-node: could NOT stop container ${containerName} of cancelled run ${run_id}`);
              });
              runCancel.onInterrupt(() => interruptContainer(containerName));
              streamWrapperEvents(child, onAgentStreamEvent);
              // Tail the hook-event feed the container is writing (one file per
              // attempt) and fold each recognized hook event into the envelope via
              // the same turn_event path the wrapper uses, so a hook Stop reaches
              // the run's stream instead of dying inside the container (§11.5.2).
              const hostHooks = join(
                process.env.AEGIS_AGENT_SESSIONS || '/var/data/agent_sessions',
                'hooks', run_id + '.a' + attempt + '.ndjson');
              hookTail = engine === 'claude'
                ? startHookEventTail(hostHooks, {
                    onLine: (line) => {
                      void runToolHookFailOpen(() => handleHookEventLine(line, {
                        engine, runId: run_id, taskId, workspaceId: workspace_id, spoolPath: hookSpoolPath,
                        emitTurn: (ev) => onAgentStreamEvent({ kind: 'turn_event', event: ev }),
                      }));
                    },
                  })
                : null;
              return await watched;
            } finally {
              promptEnvelope.cleanup();
              runCancel.onInterrupt(null);
              if (hookTail) { try { hookTail.stop(); } catch { /* best effort */ } }
              // W13: a claimed warm sandbox is single-use: destroy it after the
              // run, whether spawn failed, the run succeeded, or it was interrupted.
              if (claimed) {
                try {
                  await warmPool.release(claimed);
                } catch (err) {
                  console.warn('aegis-node: warm sandbox release failed:', err?.message ?? err);
                }
              }
            }
          };
          activeRunIds.add(run_id);
          activeRunsCount += 1;
          let result;
          try {
            result = await runWithRecovery({
              attempt: runAttempt,
              policy,
              isCancelled: () => runCancel.cancelled || runCancel.interrupted,
              onEvent: ({ type, ...rest }) => emitEnv(type, rest),
            });
            if (result.ok) {
              const harness = await harnessResults();
              emitEnv('completed', {
                status: 'COMPLETED',
                exit_code: 0,
                attempts: result.attempts,
                ...harness,
              });
              console.log(`aegis-node: run ${run_id} completed (engine=${engine}, seq=${seq}, attempts=${result.attempts})`);
            } else {
              const quota = result.last?.dockerError ? null : quotaWatch.verdict(result.last?.stderrTail);
              emitEnv('failed', {
                status: 'FAILED',
                error: result.last?.dockerError ? `container_start_failed: ${result.last.dockerError}`
                  : quota ? `${result.reason}: ${scrub(quota.text).slice(0, 500)}` : result.reason,
                ...(quota ? { diagnostic: quota.diagnostic } : {}),
                exit_code: result.last?.code ?? null,
                attempts: result.attempts,
              });
              console.log(`aegis-node: run ${run_id} ${runCancel.cancelled ? 'cancelled' : 'failed'} (engine=${engine}, reason=${result.reason}, attempts=${result.attempts})`);
            }
          } finally {
            activeRunIds.delete(run_id);
            activeRunsCount = Math.max(0, activeRunsCount - 1);
          }
        }
      },
    });
    const exportChange = createChangeExport({
      baseDir: () => workItemsDir({ mount: argv['workspace-mount'], baseDir: process.env.AEGIS_WORKITEM_DIR }),
    });
    nats.nc.subscribe(changeSubject(argv['node-id']), {
      callback: async (err, msg) => {
        if (err || !msg.reply) return;
        let request = null;
        try { request = msg.json(); } catch { /* answered as invalid */ }
        msg.respond(JSON.stringify(await exportChange(request)));
      },
    });
    nats.nc.subscribe(standbySubject(argv['node-id']), {
      callback: (err, msg) => {
        if (err) return;
        const parsed = parseStandbyPayload(msg.data);
        if (parsed) active = parsed.active;
      },
    });
    console.log('aegis-node: NATS connected');
    void outbox.drain();
  } catch (err) {
    console.warn('aegis-node: nats init failed:', err?.message ?? err);
  }
})();
// Surface init errors but don't block startup.
initPromise.catch(() => {});
