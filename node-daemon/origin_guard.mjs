// node-daemon/origin_guard.mjs — F17-Δ13 #180:
// Strict origin equality check preventing cross-subdomain credential fills.

export function isExactOriginMatch(savedOrigin, currentUrl) {
  try {
    const a = new URL(savedOrigin);
    const b = new URL(currentUrl);
    return a.protocol === b.protocol && a.hostname.toLowerCase() === b.hostname.toLowerCase() && a.port === b.port;
  } catch {
    return false;
  }
}
