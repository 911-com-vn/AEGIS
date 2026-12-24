// node-daemon/wsl_browser_relay.mjs — F17-Δ10 #88:
// Rewrite localhost preview URLs so WSL/Docker agents reach the Windows host.

export function rewriteLoopbackForWsl(urlStr, hostIP) {
  if (!hostIP) return urlStr;
  try {
    const u = new URL(urlStr);
    if (u.hostname === '127.0.0.1' || u.hostname === 'localhost') {
      u.hostname = hostIP;
      return u.toString();
    }
    return urlStr;
  } catch {
    return urlStr;
  }
}
