// node-daemon/addr_target.mjs - turn an address/DSN env value into a
// host and port for a TCP probe.
//
// Kept in its own module because node-daemon/healthcheck.mjs executes its
// checks at import time (top-level await), so the parsers cannot be unit
// tested from there.

// redisTarget accepts the two shapes a Redis address can take.
//
// The canonical one in AEGIS is "host:port" — that is what AEGIS_REDIS_ADDR
// means for every consumer: asynq's RedisClientOpt.Addr, the budget cycle
// detector (internal/budget/redis.go), the automation occurrence locker
// (internal/automation/lock.go). A "redis://..." URL is also accepted,
// because it is the only form that can carry the password a deployment's
// Redis may require.
//
// It used to be parsed with new URL() unconditionally, which threw on the
// canonical form ("Invalid URL") and silently skipped the check.
export function redisTarget(addr) {
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(addr)) {
    const u = new URL(addr);
    return { host: u.hostname, port: u.port || '6379' };
  }
  // host:port — with IPv6 in brackets: [::1]:6379
  const close = addr.lastIndexOf(']');
  const colon = addr.lastIndexOf(':');
  if (close >= 0 && colon > close) {
    return { host: addr.slice(1, close), port: addr.slice(colon + 1) };
  }
  if (colon < 0) return { host: addr, port: '6379' };
  return { host: addr.slice(0, colon), port: addr.slice(colon + 1) };
}

// redisAuth extracts optional username/password credentials from a redis:// or
// rediss:// URI, returning null for bare host:port or unauthenticated URLs.
export function redisAuth(addr) {
  if (!/^[a-z][a-z0-9+.-]*:\/\//i.test(addr)) return null;
  const u = new URL(addr);
  if (!u.password && !u.username) return null;
  return {
    username: u.username ? decodeURIComponent(u.username) : '',
    password: u.password ? decodeURIComponent(u.password) : '',
  };
}

// postgresTarget accepts the URL form ("postgres://user:pass@host:port/db",
// which is what AEGIS_PG_DSN holds) and the libpq key=value form
// ("host=... port=...").
export function postgresTarget(dsn) {
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(dsn)) {
    const u = new URL(dsn);
    return { host: u.hostname, port: u.port || '5432' };
  }
  const kv = {};
  for (const part of dsn.split(/\s+/).filter(Boolean)) {
    const i = part.indexOf('=');
    if (i > 0) kv[part.slice(0, i)] = part.slice(i + 1);
  }
  return { host: kv.host || '127.0.0.1', port: kv.port || '5432' };
}
