// node-daemon/lease.mjs — F8 Profile B lease (per spec §F8.4 "kv.create")
//
// Two backends:
//   - memory  : in-process Map (dev / no-NATS)
//   - nats    : NATS KV bucket created with `aegis_lease_<workspace>`
//               using `kv.create` which IS the CAS primitive: success iff
//               key didn't exist; conflict otherwise.
//
// `acquire(key, owner, ttlMs)` returns when the lease is uniquely held by
// `owner` for `ttlMs`. `release(key)` removes the entry. Lease state is
// always inspectable via `inspect(key)` so callers (and tests) can verify.

export class LeaseConflict extends Error {
  constructor(key) {
    super(`lease conflict on key ${key}`);
    this.key = key;
  }
}

class MemoryLease {
  constructor() {
    this.m = new Map();
    // Tail promise of a FIFO microtask queue. Each acquire/release
    // chains onto the tail so concurrent callers actually race.
    this._tail = Promise.resolve();
  }
  async _withLock(fn) {
    // Build a fresh promise for this op; capture its resolver. We
    // schedule `release` BEFORE awaiting `prev` so the next op's
    // chain is wired correctly even on exceptions.
    const prev = this._tail;
    let release;
    const next = new Promise((r) => { release = r; });
    this._tail = next;
    await prev;
    try {
      return await fn();
    } finally {
      release();
    }
  }
  async acquire(key, { owner, ttlMs }) {
    return this._withLock(() => {
      const now = Date.now();
      const existing = this.m.get(key);
      if (existing && existing.expires > now) {
        throw new LeaseConflict(key);
      }
      this.m.set(key, { owner, expires: now + ttlMs });
    });
  }
  async release(key) {
    return this._withLock(() => { this.m.delete(key); });
  }
  async inspect(key) {
    return this.m.get(key) ?? null;
  }
}

class NatsLease {
  constructor(kv) {
    this.kv = kv;
  }
  async acquire(key, ownerOrOpts, ttlMsArg) {
    const owner = typeof ownerOrOpts === 'object' && ownerOrOpts !== null ? ownerOrOpts.owner : ownerOrOpts;
    const ttlMs = typeof ownerOrOpts === 'object' && ownerOrOpts !== null ? ownerOrOpts.ttlMs : ttlMsArg;
    try {
      // kv.create IS the CAS op — succeeds iff key didn't exist.
      await this.kv.create(
        key,
        Buffer.from(JSON.stringify({ owner, expires: Date.now() + ttlMs })),
        { ttl: ttlMs },
      );
    } catch (err) {
      if (err?.code === 'KEY_EXISTS' || /KeyExists/i.test(String(err?.message ?? ''))) {
        throw new LeaseConflict(key);
      }
      throw err;
    }
  }
  async release(key) {
    await this.kv.delete(key);
  }
  async inspect(key) {
    const e = await this.kv.get(key);
    return e ? JSON.parse(Buffer.from(e.value).toString()) : null;
  }
}

/**
 * createLease({backend, ...}) → Lease
 *
 * Backend selection: env `AEGIS_LEASE_BACKEND` defaults to "memory".
 * For the nats backend, use openNatsLease() which opens a connection.
 */
export function createLease({
  backend = process.env.AEGIS_LEASE_BACKEND ?? 'memory',
  natsUrl,
  bucket = 'aegis_lease',
} = {}) {
  if (backend === 'memory') return new MemoryLease();
  if (backend === 'nats') {
    throw new Error('NATS lease backend requires passing kv client; use openNatsLease()');
  }
  throw new Error(`unknown lease backend: ${backend}`);
}

/**
 * openNatsLease({natsUrl, bucket}) — opens its own NATS connection,
 * creates the bucket if missing, and returns a Lease backed by NATS KV.
 * Used by long-running node-daemon deployments.
 */
export async function openNatsLease({
  natsUrl = 'nats://localhost:4222',
  bucket = 'aegis_lease',
} = {}) {
  // Lazy-loaded to avoid a hard dependency on the NATS package for the
  // memory-only path (tests, dev).
  const { createNatsClient } = await import('./nats_client.mjs');
  const client = await createNatsClient({ url: natsUrl });
  const js = client.js;
  if (!js || typeof js.views?.kv !== 'function') {
    throw new Error('NATS JetStream KV API unavailable on client.js');
  }
  const kv = await js.views.kv(bucket);
  return new NatsLease(kv);
}
