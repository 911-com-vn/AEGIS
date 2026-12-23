// node-daemon/watchdog.mjs — F17-Δ5 #9: Daemon heartbeat watchdog (10m dead-man switch).
//
// Periodically writes a heartbeat file timestamp; a separate check reports stale
// if the main loop stopped advancing past maxStaleMs (default 10 minutes),
// allowing systemd/supervisor to cleanly restart a hung daemon.

import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname } from 'node:path';

export const DEFAULT_MAX_STALE_MS = 10 * 60 * 1000;

export function touchHeartbeat(filePath, now = Date.now()) {
  if (!filePath) return;
  mkdirSync(dirname(filePath), { recursive: true });
  writeFileSync(filePath, JSON.stringify({ ts: now, pid: process.pid }), 'utf8');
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
  now = Date.now,
} = {}) {
  touchHeartbeat(filePath, now());
  const timer = setInterval(() => {
    const status = checkHeartbeat(filePath, { maxStaleMs, now: now() });
    if (!status.healthy && status.reason === 'stale_heartbeat') {
      onStale(status);
      return;
    }
    touchHeartbeat(filePath, now());
  }, intervalMs);
  if (typeof timer.unref === 'function') timer.unref();
  return () => clearInterval(timer);
}
