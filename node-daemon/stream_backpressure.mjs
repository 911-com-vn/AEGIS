// node-daemon/stream_backpressure.mjs — F17-Δ7 #28:
// Bounded backpressure buffer for subagent stdout streams so a noisy child
// cannot OOM the node daemon.

export function createBackpressureQueue({ maxItems = 256, maxBytes = 1024 * 1024 } = {}) {
  const items = [];
  let bytes = 0;
  let dropped = 0;

  return {
    push(chunk) {
      const str = String(chunk ?? '');
      const len = Buffer.byteLength(str, 'utf8');
      items.push({ str, len });
      bytes += len;
      while (items.length > maxItems || bytes > maxBytes) {
        const old = items.shift();
        bytes -= old.len;
        dropped += 1;
      }
    },
    drain() {
      const out = items.map((x) => x.str);
      items.length = 0;
      bytes = 0;
      return out;
    },
    stats() {
      return { buffered: items.length, bytes, dropped };
    },
  };
}
