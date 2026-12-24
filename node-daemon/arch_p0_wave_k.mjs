// node-daemon/arch_p0_wave_k.mjs — F17-Δ21 Wave K Arch P0 helpers:
// #301 runtime circuit breaker
// #321 stdout control boundary framing
// #331 process group reap args
// #332 escalating stop sequence
// #341 Windows kill-on-close job policy descriptor
// #342 Windows credential dir ACL hint
// #400 control RPC completion timeout

export function createRuntimeCircuitBreaker({ maxFailures = 3, cooldownMs = 60_000, now = () => Date.now() } = {}) {
  let failures = 0;
  let openUntil = 0;
  return {
    canAttempt: () => now() >= openUntil,
    recordSuccess() {
      failures = 0;
      openUntil = 0;
    },
    recordFailure() {
      failures += 1;
      if (failures >= maxFailures) openUntil = now() + cooldownMs;
      return openUntil > now();
    },
    isOpen: () => now() < openUntil,
  };
}

export const CONTROL_FRAME_PREFIX = 'AEGIS_CTRL:';

export function encodeControlFrame(obj) {
  return `${CONTROL_FRAME_PREFIX}${JSON.stringify(obj)}\n`;
}

export function decodeControlFrame(line) {
  if (!String(line).startsWith(CONTROL_FRAME_PREFIX)) return null;
  try {
    return JSON.parse(String(line).slice(CONTROL_FRAME_PREFIX.length));
  } catch {
    return null;
  }
}

export function buildGroupKillTargets(pid, platform = process.platform) {
  if (!Number.isInteger(pid) || pid <= 0) return [];
  if (platform === 'win32') return [{ cmd: 'taskkill', args: ['/PID', String(pid), '/T', '/F'] }];
  return [{ signalTarget: -pid }];
}

export function buildEscalatingStopSteps(graceMs = 3_000) {
  return [
    { signal: 'SIGINT', waitMs: graceMs },
    { signal: 'SIGTERM', waitMs: graceMs },
    { signal: 'SIGKILL', waitMs: 500 },
  ];
}

export function windowsJobObjectConfig() {
  return Object.freeze({ killOnJobClose: true, breakawayOk: false });
}

export function windowsUserOnlyAclCommand(dirPath) {
  return `icacls "${dirPath}" /inheritance:r /grant:r "%USERNAME%:(OI)(CI)F"`;
}

export async function withControlTimeout(promise, timeoutMs = 5_000, label = 'control-rpc') {
  let timer;
  const timeout = new Promise((_, reject) => {
    timer = setTimeout(() => reject(new Error(`${label} timed out after ${timeoutMs}ms`)), timeoutMs);
    timer.unref?.();
  });
  try {
    return await Promise.race([promise, timeout]);
  } finally {
    clearTimeout(timer);
  }
}
