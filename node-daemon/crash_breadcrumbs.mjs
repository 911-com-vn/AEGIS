// node-daemon/crash_breadcrumbs.mjs — F17-Δ8 #95:
// Bounded crash breadcrumbs ring buffer (adapted from Orca `crash-reporting/`).

export function createBreadcrumbRing(maxEntries = 50) {
  const buf = [];
  return {
    add(category, message, data) {
      buf.push({ ts: new Date().toISOString(), category, message: String(message ?? '').slice(0, 300), data });
      if (buf.length > maxEntries) buf.shift();
    },
    snapshot() {
      return [...buf];
    },
    clear() {
      buf.length = 0;
    },
  };
}
