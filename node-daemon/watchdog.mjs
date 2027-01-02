// node-daemon/watchdog.mjs — F17-Δ5 #9: Daemon heartbeat watchdog (10m dead-man switch).
//
// Periodically writes a heartbeat file timestamp; a separate check reports stale
// if the main loop stopped advancing past maxStaleMs (default 10 minutes),
// allowing systemd/supervisor to cleanly restart a hung daemon.

import { mkdirSync, readFileSync, writeSync } from 'node:fs';
import { dirname } from 'node:path';
import { Worker } from 'node:worker_threads';
import { writeAtomicJson } from './atomic_json.mjs';
import { DEFAULT_SLEEP_JUMP_MS } from './sleep_safety.mjs';
import { HEARTBEAT_BYTES, createHeartbeatView, writeHeartbeat } from './watchdog_worker.mjs';

export const DEFAULT_MAX_STALE_MS = 10 * 60 * 1000;

export function touchHeartbeat(filePath, now = Date.now()) {
  if (!filePath) return;
  mkdirSync(dirname(filePath), { recursive: true });
  writeAtomicJson(filePath, { ts: now, pid: process.pid }, { mode: 0o600 });
}

export function checkHeartbeat(filePath, { maxStaleMs = DEFAULT_MAX_STALE_MS, now = Date.now() } = {}) {
  try {
    const raw = JSON.parse(readFileSync(filePath, 'utf8'));
    const ts = Number(raw?.ts ?? 0);
    if (!Number.isFinite(ts) || ts <= 0) {
      return { healthy: false, ageMs: Infinity, reason: 'invalid_timestamp' };
    }
    const ageMs = Math.max(0, now - ts);
    if (ageMs > maxStaleMs) {
      return { healthy: false, ageMs, reason: 'stale_heartbeat' };
    }
    return { healthy: true, ageMs, reason: 'ok' };
  } catch (err) {
    return { healthy: false, ageMs: Infinity, reason: err?.code || 'read_error' };
  }
}

export function startHeartbeatLoop({
  filePath,
  intervalMs = 30000,
  maxStaleMs = DEFAULT_MAX_STALE_MS,
  onStale = () => process.exit(1),
  getPowerEvents = () => [],
  now = Date.now,
} = {}) {
  touchHeartbeat(filePath, now());
  const timer = setInterval(() => {
    const curNow = now();
    const status = checkHeartbeat(filePath, { maxStaleMs, now: curNow });
    if (!status.healthy && status.reason === 'stale_heartbeat') {
      const episode = classifySilenceEpisode({
        startedAt: curNow - status.ageMs,
        now: curNow,
        timeoutMs: maxStaleMs,
        powerEvents: getPowerEvents(),
      });
      if (episode.action === 'ignore') {
        touchHeartbeat(filePath, curNow);
        return;
      }
      if (episode.action === 'restart') {
        onStale({ ...status, episode });
        return;
      }
    }
    touchHeartbeat(filePath, curNow);
  }, intervalMs);
  if (typeof timer.unref === 'function') timer.unref();
  return () => clearInterval(timer);
}

// F17-Δ6 #32: Two-tier stall->hang classification + OS sleep compensation
// (adapted from Orca `hang-stall-tier.ts` & `hang-sleep-association.ts`).
export const HANG_FAST_TICK_WINDOW_MS = 60_000;
export const HANG_SLOW_TICK_INTERVAL_MS = 30_000;

export function tierForSilence(unresponsiveMs, timeoutMs = DEFAULT_MAX_STALE_MS) {
  return unresponsiveMs > timeoutMs ? 'hang' : 'stall';
}

export function suspendedSince(powerEvents = [], startedAt = 0) {
  return powerEvents.some((e) => e?.event === 'suspend' && Number(e?.observedAt ?? 0) >= startedAt);
}

export function shouldStampHangTick(now, hangStartedAt, lastWrittenAt) {
  if (now <= lastWrittenAt) return false;
  if (now - hangStartedAt < HANG_FAST_TICK_WINDOW_MS) return true;
  return now - lastWrittenAt >= HANG_SLOW_TICK_INTERVAL_MS;
}

export function classifySilenceEpisode({ startedAt, now, timeoutMs = DEFAULT_MAX_STALE_MS, powerEvents = [] }) {
  const unresponsiveMs = Math.max(0, now - startedAt);
  if (suspendedSince(powerEvents, startedAt)) {
    return { tier: 'sleep_ignored', unresponsiveMs, action: 'ignore' };
  }
  const tier = tierForSilence(unresponsiveMs, timeoutMs);
  return { tier, unresponsiveMs, action: tier === 'hang' ? 'restart' : 'warn' };
}

// 911-688: worker-thread event-loop watchdog. The main thread only ticks a
// SharedArrayBuffer heartbeat; a worker thread keeps polling it, so a blocked
// main loop can no longer freeze the watchdog itself.
export const DEFAULT_SOFT_STALL_MS = 1_000;
export const DEFAULT_HARD_STALL_MS = DEFAULT_MAX_STALE_MS;
export const DEFAULT_HARD_EXIT_CODE = 70; // EX_SOFTWARE

const diagnostic = (line) => { try { writeSync(2, `aegis-watchdog: ${line}\n`); } catch { /* surfaced via onError */ } };

export function startEventLoopWatchdog({
  softMs = DEFAULT_SOFT_STALL_MS,
  hardMs = DEFAULT_HARD_STALL_MS,
  tickMs = 100,
  pollMs = 100,
  sleepJumpMs = DEFAULT_SLEEP_JUMP_MS,
  hardExitCode = DEFAULT_HARD_EXIT_CODE,
  breadcrumbs = null,
  onSoftStall = (info) => console.warn(`aegis-watchdog: soft stall gapMs=${Math.round(info.gapMs)} op=${info.label}`),
  // Runs on the main thread once it yields, so it must not rely on a signal
  // (a SIGTERM listener would be queued behind the very stall we report).
  onHardStall = () => process.exit(hardExitCode),
  onError = () => {},
  now = Date.now,
} = {}) {
  const sab = new SharedArrayBuffer(HEARTBEAT_BYTES);
  const view = createHeartbeatView(sab);
  let operation = 'idle', online = false, stopped = false;
  const beat = () => writeHeartbeat(view, { monoNs: process.hrtime.bigint(), wallMs: now(), label: operation });
  const tick = setInterval(beat, tickMs);
  tick.unref?.();
  beat();

  let settle;
  const ready = new Promise((resolve, reject) => { settle = { resolve, reject }; });
  // Failures are surfaced by the diagnostic and onError; this only keeps an
  // unawaited `ready` from crashing the process.
  ready.catch(() => {});

  let worker = null;
  try {
    worker = new Worker(new URL('./watchdog_worker.mjs', import.meta.url), {
      workerData: { aegisWatchdog: true, sab, softMs, hardMs, pollMs, sleepJumpMs },
      execArgv: [], // a plain file URL: must not inherit --input-type from --eval
    });
  } catch (err) {
    diagnostic(`worker start failed: ${err?.message ?? err}`);
    onError(err);
    settle.reject(err);
  }
  if (worker) {
    worker.unref();
    worker.on('message', (msg) => {
      if (msg?.type === 'ready') {
        online = true;
        settle.resolve();
      } else if (msg?.type === 'soft-stall' || msg?.type === 'hard-stall') {
        breadcrumbs?.add('watchdog', `${msg.type} gapMs=${Math.round(msg.gapMs)} op=${msg.label}`);
        if (msg.type === 'hard-stall') onHardStall(msg);
        else onSoftStall(msg);
      }
    });
    worker.on('error', (err) => {
      diagnostic(`worker error: ${err?.stack ?? err}`);
      onError(err);
      if (!online) settle.reject(err);
    });
    worker.on('exit', (code) => { if (!stopped && code !== 0) diagnostic(`worker exited unexpectedly code=${code}`); });
  }

  return {
    ready,
    setOperation(label) {
      operation = String(label ?? '');
      beat();
    },
    stop() {
      stopped = true;
      clearInterval(tick);
      return worker ? worker.terminate() : Promise.resolve();
    },
  };
}
