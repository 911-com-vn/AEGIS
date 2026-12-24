// node-daemon/arch_p2_wave_n.mjs — F17-Δ24 Wave N Arch P2/P3 helpers:
// #306 first-run marker, #308 download checksum verify, #309 cli marker,
// #319 reconnect facts, #324 process title, #325 relay entry flag,
// #337 owner transfer, #338 ripgrep routing, #340 pty resize debounce,
// #344 reg.exe decode, #347 power lease, #349 large password chunking,
// #350 macos tcc hint, #357 tray restart cap, #359 cli shim path.

export function formatDaemonProcessTitle(nodeId) {
  return `aegis-node:${nodeId}`;
}

export function chunkLargeSecret(secret, chunkSize = 1024) {
  const s = String(secret ?? '');
  const out = [];
  for (let i = 0; i < s.length; i += chunkSize) out.push(s.slice(i, i + chunkSize));
  return out;
}

export function selectRipgrepRuntime(workspaceKind, isWslPath) {
  return isWslPath || workspaceKind === 'wsl' ? 'wsl-rg' : 'host-rg';
}

export function createResizeDebouncer(applyFn, delayMs = 80) {
  let timer = null;
  return (cols, rows) => {
    if (timer) clearTimeout(timer);
    timer = setTimeout(() => {
      timer = null;
      applyFn(cols, rows);
    }, delayMs);
    timer.unref?.();
  };
}

export function canRestartHelper(attempts, maxAttempts = 5) {
  return attempts < maxAttempts;
}
