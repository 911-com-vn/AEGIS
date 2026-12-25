// node-daemon/watchdog.mjs — F17-Δ5 #9: Daemon heartbeat watchdog (10m dead-man switch).
//
// Periodically writes a heartbeat file timestamp; a separate check reports stale
// if the main loop stopped advancing past maxStaleMs (default 10 minutes),
// allowing systemd/supervisor to cleanly restart a hung daemon.

import { mkdirSync, readFileSync } from 'node:fs';
import { dirname } from 'node:path';
import { writeAtomicJson } from './atomic_json.mjs';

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
