// node-daemon/concurrency_wave_i.mjs — F17-Δ19 Wave I helpers:
// #256 mapWithConcurrency, #257 capability probe cache, #258 event-loop yield,
// #259 abort-aware delay, #263 statement cache, #268 foreign SQLite read-only URI,
// #272 reader pause holds, #276 fs.watch batch window, #278 windows deleted dir guard,
// #282 proxy env propagation, #284 network error translator.

export async function mapWithConcurrency(items, limit, fn) {
  const cap = Math.max(1, limit || 1);
  const results = new Array(items.length);
  let nextIdx = 0;
  async function worker() {
    while (nextIdx < items.length) {
      const i = nextIdx++;
      results[i] = await fn(items[i], i);
    }
  }
  await Promise.all(Array.from({ length: Math.min(cap, items.length) }, worker));
  return results;
}

export function createCapabilityProbeCache({ ttlMs = 60_000, now = () => Date.now() } = {}) {
  const cache = new Map();
  return {
    get(key, version) {
      const hit = cache.get(key);
      if (!hit || hit.version !== version || now() - hit.at > ttlMs) return null;
      return hit.value;
    },
    set(key, version, value) {
      cache.set(key, { version, value, at: now() });
    },
  };
}

export function yieldEventLoop() {
  return new Promise((resolve) => setImmediate(resolve));
}

export function abortAwareDelay(ms, signal) {
  if (signal?.aborted) return Promise.reject(signal.reason ?? new Error('aborted'));
  return new Promise((resolve, reject) => {
    const t = setTimeout(() => {
      signal?.removeEventListener('abort', onAbort);
      resolve();
    }, ms);
    const onAbort = () => {
      clearTimeout(t);
      reject(signal.reason ?? new Error('aborted'));
    };
    signal?.addEventListener('abort', onAbort, { once: true });
  });
}

export function createStatementCache() {
  const dbs = new WeakMap();
  return function getOrPrepare(db, sql, prepareFn) {
    let map = dbs.get(db);
    if (!map) {
      map = new Map();
      dbs.set(db, map);
    }
    if (!map.has(sql)) map.set(sql, prepareFn(sql));
    return map.get(sql);
  };
}

export function formatReadOnlySqliteUri(filePath) {
  return `file:${String(filePath).replaceAll('\\', '/')}?mode=ro`;
}

export function createReaderPauseHolds(stream) {
  const holds = new Set();
  return {
    acquire(id) {
      holds.add(id);
      if (holds.size === 1) stream.pause?.();
    },
    release(id) {
      holds.delete(id);
      if (holds.size === 0) stream.resume?.();
    },
    count: () => holds.size,
  };
}

export function createFsWatchBatcher(flushFn, windowMs = 100) {
  const pending = new Set();
  let timer = null;
  return {
    push(file) {
      pending.add(file);
      if (!timer) {
        timer = setTimeout(() => {
          timer = null;
          const batch = [...pending];
          pending.clear();
          flushFn(batch);
        }, windowMs);
        timer.unref?.();
      }
    },
    flushNow() {
      if (timer) clearTimeout(timer);
      timer = null;
      const batch = [...pending];
      pending.clear();
      if (batch.length > 0) flushFn(batch);
    },
  };
}

export function isWindowsDeletedDirError(err) {
  const code = err?.code;
  return code === 'EPERM' || code === 'ENOENT' || code === 'EBUSY';
}

export function buildChildProxyEnv(env = {}) {
  const out = {};
  for (const k of ['HTTP_PROXY', 'HTTPS_PROXY', 'ALL_PROXY', 'NO_PROXY']) {
    if (env[k]) out[k] = env[k];
  }
  const existing = out.NO_PROXY ? out.NO_PROXY.split(',').map((s) => s.trim()) : [];
  for (const host of ['127.0.0.1', 'localhost', '::1']) {
    if (!existing.includes(host)) existing.push(host);
  }
  out.NO_PROXY = existing.filter(Boolean).join(',');
  return out;
}

export function translateNetworkError(code) {
  const c = String(code ?? '').toUpperCase();
  if (c === 'ECONNRESET') return 'Connection was reset by remote peer; retry with backoff.';
  if (c === 'ETIMEDOUT') return 'Network request timed out; verify gateway/proxy reachability.';
  if (c.includes('CERT')) return 'TLS certificate verification failed; configure OS CA or NODE_EXTRA_CA_CERTS.';
  return `Network error (${c || 'UNKNOWN'}).`;
}
