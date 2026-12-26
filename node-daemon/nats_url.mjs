// node-daemon/nats_url.mjs — the NATS client does not read credentials from a
// server URL, so split them off; and never print them.

/** connect() options for a URL of the form scheme://[user:pass@]host:port. */
export function natsConnectOptions(rawUrl) {
  let u;
  try {
    u = new URL(rawUrl);
  } catch {
    return { servers: rawUrl };
  }
  if (!u.username) return { servers: rawUrl };
  const user = decodeURIComponent(u.username);
  const pass = decodeURIComponent(u.password);
  u.username = '';
  u.password = '';
  const opts = { servers: u.href.replace(/\/$/, ''), user, pass };
  // tls:// must really mean TLS, not "TLS if the server offers it".
  if (u.protocol === 'tls:') opts.tls = {};
  return opts;
}

/** The URL with any credentials masked, for logs. */
export function redactNatsUrl(rawUrl) {
  return String(rawUrl).replace(/\/\/[^/@\s]+@/, '//***@');
}
