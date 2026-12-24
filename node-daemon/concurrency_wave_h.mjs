// node-daemon/concurrency_wave_h.mjs — F17-Δ18 Wave H System P0 primitives:
// #252 in-flight promise dedupe
// #253 coalescing keyed runner
// #255 keyed serialized operations
// #261 WAL checkpointer config & threshold
// #262 SQLITE_BUSY log throttling
// #273 bounded worker output drain
// #275 physical process exit tracker
// #277 watcher ignore dirs
// #281 OS system CA discovery hint

import fs from 'node:fs';

export function createInFlightDedupe() {
  const inflight = new Map();
  return function run(key, fn) {
    if (inflight.has(key)) return inflight.get(key);
    const p = Promise.resolve()
      .then(fn)
      .finally(() => inflight.delete(key));
    inflight.set(key, p);
    return p;
  };
}

export function createCoalescingKeyedRunner(fn) {
  const running = new Set();
  const rerun = new Set();
  async function execute(key) {
    if (running.has(key)) {
      rerun.add(key);
      return;
    }
    running.add(key);
    try {
      do {
        rerun.delete(key);
        await fn(key);
      } while (rerun.has(key));
    } finally {
      running.delete(key);
    }
  }
  return execute;
}

export function createKeyedSerializer() {
  const tails = new Map();
  return function enqueue(key, fn) {
    const prev = tails.get(key) ?? Promise.resolve();
    const next = prev.catch(() => {}).then(fn);
    tails.set(key, next);
    next.finally(() => {
      if (tails.get(key) === next) tails.delete(key);
    });
    return next;
  };
}

export const WAL_CHECKPOINT_DEFAULTS = Object.freeze({
  commitsPerCheckpoint: 64,
  shortestGapMs: 1_000,
  longestCloseWaitMs: 5_000,
});

export function shouldCheckpointWal(commitsSinceLast, lastCheckpointAtMs, nowMs, cfg = WAL_CHECKPOINT_DEFAULTS) {
  return commitsSinceLast >= cfg.commitsPerCheckpoint && nowMs - lastCheckpointAtMs >= cfg.shortestGapMs;
}

export function createBusyDbThrottle({ reportAfterMs = 60_000, newPeriodAfterMs = 300_000 } = {}) {
  let firstBusyAt = null;
  let lastReportAt = -Infinity;
  let count = 0;
  return function record(nowMs) {
    if (firstBusyAt === null || nowMs - (lastReportAt === -Infinity ? firstBusyAt : lastReportAt) > newPeriodAfterMs) {
      firstBusyAt = nowMs;
      count = 0;
    }
    count += 1;
    if (nowMs - firstBusyAt >= reportAfterMs && nowMs - lastReportAt >= reportAfterMs) {
      lastReportAt = nowMs;
      return { report: true, count };
    }
    return { report: false, count };
  };
}

export function createBoundedOutputDrain(maxBytes = 256 * 1024) {
  const chunks = [];
  let total = 0;
  let truncated = false;
  return {
    push(chunk) {
      const buf = Buffer.isBuffer(chunk) ? chunk : Buffer.from(String(chunk), 'utf8');
      if (total >= maxBytes) {
        truncated = true;
        return false;
      }
      const remaining = maxBytes - total;
      if (buf.length > remaining) {
        chunks.push(buf.subarray(0, remaining));
        total += remaining;
        truncated = true;
        return false;
      }
      chunks.push(buf);
      total += buf.length;
      return true;
    },
    text: () => Buffer.concat(chunks).toString('utf8'),
    bytes: () => total,
    isTruncated: () => truncated,
  };
}

export function createPhysicalExitTracker() {
  const states = new Map();
  return {
    markPipeClosed(pid) {
      const s = states.get(pid) ?? { pipeClosed: false, exited: false };
      s.pipeClosed = true;
      states.set(pid, s);
    },
    markExited(pid, code = 0) {
      const s = states.get(pid) ?? { pipeClosed: false, exited: false };
      s.exited = true;
      s.code = code;
      states.set(pid, s);
    },
    canCleanWorkspace(pid) {
      return Boolean(states.get(pid)?.exited);
    },
  };
}

export const WATCHER_IGNORE_DIRS = Object.freeze([
  '.git',
  'node_modules',
  'dist',
  'build',
  'target',
  '__pycache__',
  '.next',
]);

export function shouldIgnoreWatchPath(filePath) {
  const normalized = String(filePath).replaceAll('\\', '/');
  return WATCHER_IGNORE_DIRS.some((dir) => normalized.split('/').includes(dir));
}

export function detectSystemCaBundle(env = process.env, existsFn = fs.existsSync) {
  if (env.NODE_EXTRA_CA_CERTS && existsFn(env.NODE_EXTRA_CA_CERTS)) {
    return env.NODE_EXTRA_CA_CERTS;
  }
  const candidates = [
    '/etc/ssl/certs/ca-certificates.crt',
    '/etc/pki/tls/certs/ca-bundle.crt',
    '/etc/ssl/cert.pem',
  ];
  return candidates.find((p) => existsFn(p)) ?? null;
}
