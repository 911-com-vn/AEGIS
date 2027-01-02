// node-daemon/watchdog_worker.mjs — 911-688: worker-thread event-loop watchdog.
//
// Runs in a worker_threads thread so it keeps polling while the main JS thread
// is blocked. The main thread publishes a lock-free seqlock heartbeat (even/odd
// sequence counter via Atomics, monotonic timestamp, wall timestamp, 256-byte
// UTF-8 operation label) in a SharedArrayBuffer; this thread reads and reports.

import { writeSync } from 'node:fs';
import { isMainThread, parentPort, workerData } from 'node:worker_threads';
import { DEFAULT_SLEEP_JUMP_MS, isSleepJump } from './sleep_safety.mjs';

export const LABEL_BYTES = 256;
export const HEARTBEAT_BYTES = 24 + LABEL_BYTES;
const SEQ_INDEX = 0; // Int32: even = consistent, odd = write in progress
const MONO_INDEX = 0; // BigInt64 ns from process.hrtime (Atomics rejects float arrays)
const WALL_INDEX = 1; // BigInt64 ms from Date.now
const LABEL_OFFSET = 24;
const encoder = new TextEncoder();
const decoder = new TextDecoder();

export function createHeartbeatView(sab) {
  return { i32: new Int32Array(sab, 0, 1), i64: new BigInt64Array(sab, 8, 2), bytes: new Uint8Array(sab) };
}

// Single writer (main thread). The sequence counter is odd while the payload
// is being written, so a reader that sees an odd or changed counter retries.
export function writeHeartbeat(view, { monoNs, wallMs, label = '' }) {
  const { i32, i64, bytes } = view;
  Atomics.add(i32, SEQ_INDEX, 1);
  Atomics.store(i64, MONO_INDEX, monoNs);
  Atomics.store(i64, WALL_INDEX, BigInt(Math.round(wallMs)));
  const slot = bytes.subarray(LABEL_OFFSET, LABEL_OFFSET + LABEL_BYTES);
  const { written } = encoder.encodeInto(String(label), slot);
  slot.fill(0, written);
  Atomics.add(i32, SEQ_INDEX, 1);
}

export function readHeartbeat(view, maxRetries = 64) {
  const { i32, i64, bytes } = view;
  for (let attempt = 0; attempt <= maxRetries; attempt += 1) {
    const seq = Atomics.load(i32, SEQ_INDEX);
    if (seq & 1) continue;
    const monoNs = Atomics.load(i64, MONO_INDEX);
    const wallMs = Number(Atomics.load(i64, WALL_INDEX));
    const raw = bytes.slice(LABEL_OFFSET, LABEL_OFFSET + LABEL_BYTES);
    if (Atomics.load(i32, SEQ_INDEX) !== seq) continue;
    const end = raw.indexOf(0);
    return { seq, monoMs: Number(monoNs) / 1e6, wallMs, label: decoder.decode(end === -1 ? raw : raw.subarray(0, end)) };
  }
  return null;
}

// Pure stall state machine, one call per worker poll. Reports each stall
// episode once (soft, then hard) and stays quiet again once the main thread
// resumes ticking.
export function createStallDetector({
  softMs, hardMs, pollMs = 100, sleepJumpMs = DEFAULT_SLEEP_JUMP_MS,
  nowMonoMs = () => Number(process.hrtime.bigint()) / 1e6, nowWallMs = Date.now,
  onSoftStall = () => {}, onHardStall = () => {},
} = {}) {
  let lastPollMonoMs = null;
  let softReported = false;
  let hardReported = false;
  return {
    sample(heartbeat) {
      const mono = nowMonoMs();
      // How long this observer's own timer was frozen. An OS suspend freezes
      // the worker too, so that part of the gap is not a main-thread stall.
      const observerDelayMs = lastPollMonoMs === null ? 0 : Math.max(0, mono - lastPollMonoMs - pollMs);
      lastPollMonoMs = mono;
      const monoDeltaMs = mono - heartbeat.monoMs;
      const gapMs = Math.max(0, monoDeltaMs - observerDelayMs);
      const sleepJump = isSleepJump({ wallDeltaMs: nowWallMs() - heartbeat.wallMs, monoDeltaMs, thresholdMs: sleepJumpMs });
      const info = { gapMs, label: heartbeat.label };
      if (sleepJump || gapMs <= softMs) {
        softReported = hardReported = false;
        return { state: sleepJump ? 'sleep_jump' : 'ok', ...info };
      }
      const state = gapMs > hardMs ? 'hard' : 'soft';
      if (state === 'hard' && !hardReported) {
        softReported = hardReported = true;
        onHardStall(info);
      } else if (!softReported) {
        softReported = true;
        onSoftStall(info);
      }
      return { state, ...info };
    },
  };
}

function runWorker() {
  const { sab, softMs, hardMs, pollMs, sleepJumpMs } = workerData;
  if (!(sab instanceof SharedArrayBuffer) || !(softMs > 0) || !(hardMs > 0) || !(pollMs > 0)) {
    throw new Error('aegis-watchdog: invalid workerData');
  }
  const view = createHeartbeatView(sab);
  // Synchronous write: must land even while the main thread is blocked.
  const report = (kind, info) => {
    writeSync(2, `aegis-watchdog: ${kind} stall gapMs=${Math.round(info.gapMs)} op=${JSON.stringify(info.label)}\n`);
    parentPort.postMessage({ type: `${kind}-stall`, gapMs: info.gapMs, label: info.label });
  };
  const detector = createStallDetector({
    softMs, hardMs, pollMs, sleepJumpMs,
    onSoftStall: (info) => report('soft', info),
    onHardStall: (info) => report('hard', info),
  });
  const timer = setInterval(() => {
    const heartbeat = readHeartbeat(view);
    if (heartbeat) detector.sample(heartbeat);
  }, pollMs);
  parentPort.postMessage({ type: 'ready' });
}

if (!isMainThread && workerData?.aegisWatchdog) runWorker();
