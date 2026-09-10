// node-daemon/secret_scrub.mjs — stop credentials leaving through the event stream.
//
// Adopted from Claude Managed Agents' security model, which is explicit that
// tokens must never be reachable by generated code because "once an attacker
// has those tokens, they can spawn fresh, unrestricted sessions". AEGIS must
// hand a provider credential to the agent process, so the token IS reachable
// inside the sandbox. What AEGIS can guarantee is the other half: the token
// never LEAVES the boundary in the record of what happened.
//
// Why this matters here specifically: agent stdout is forwarded verbatim into
// envelope events (arch 5.1), which flow to NATS, the gateway, SSE subscribers
// and the append-only audit ledger, which is never deleted (arch 15.2). An
// agent that prints its own environment, or that is talked into printing it by
// a prompt injection, would write the key into permanent storage.
//
// The scrubber replaces only values it was TOLD are secret. It never guesses
// from a pattern, so ordinary text is never mangled.

/** Variable names whose VALUES are treated as secrets. */
export const SECRET_NAME_RE = /(KEY|TOKEN|SECRET|PASSWORD|CREDENTIAL)/i;

/**
 * Values shorter than this are not scrubbed. A 3-character "secret" would
 * match ordinary prose everywhere and turn the event stream to noise.
 */
export const MIN_SECRET_LENGTH = 8;

/**
 * Extract the secret {name, value} pairs from an environment map.
 * @param {Record<string, string|undefined>} env
 * @returns {{name: string, value: string}[]}
 */
export function collectSecrets(env = {}) {
  const out = [];
  for (const [name, value] of Object.entries(env ?? {})) {
    if (typeof value !== 'string') continue;
    if (!SECRET_NAME_RE.test(name)) continue;
    if (value.length < MIN_SECRET_LENGTH) continue;
    out.push({ name, value });
  }
  return out;
}

/**
 * Build a scrub function from a set of secrets.
 *
 * Secrets are applied longest-first so that when one secret contains another,
 * the longer (more specific) one is replaced first and no fragment of it
 * survives as the tail of the shorter replacement.
 *
 * With no secrets the returned function is the identity, so the fast path
 * costs nothing.
 *
 * @param {{name: string, value: string}[]} secrets
 * @returns {(text: string) => string}
 */
export function createSecretScrubber(secrets) {
  const items = (secrets ?? [])
    .filter((s) => s && typeof s.value === 'string' && s.value.length >= MIN_SECRET_LENGTH)
    .slice()
    .sort((a, b) => b.value.length - a.value.length);

  if (items.length === 0) return (text) => text;

  return (text) => {
    if (typeof text !== 'string' || text === '') return text;
    let out = text;
    for (const { name, value } of items) {
      if (out.includes(value)) {
        // split/join rather than RegExp: no escaping, and no regex semantics
        // can leak from a credential that happens to contain metacharacters.
        out = out.split(value).join('[REDACTED:' + name + ']');
      }
    }
    return out;
  };
}

/**
 * Deep-scrub every string inside a JSON-ish value (objects, arrays, primitives).
 * TurnEvents carry nested message content, so scrubbing the top level only
 * would leave the credential inside messages[].content.
 *
 * @param {*} value
 * @param {(text: string) => string} scrub
 * @returns {*}
 */
export function scrubDeep(value, scrub) {
  if (typeof value === 'string') return scrub(value);
  if (Array.isArray(value)) return value.map((v) => scrubDeep(v, scrub));
  if (value && typeof value === 'object') {
    const out = {};
    for (const [k, v] of Object.entries(value)) out[k] = scrubDeep(v, scrub);
    return out;
  }
  return value;
}
