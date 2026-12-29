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
//
// What it does not catch: a secret that the agent encoded (base64, reversed), a
// piece of one that something cut before the daemon saw it, and one whose lines
// arrive as separate events (a PEM key printed by a command line engine).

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

/** What to look for, longest first: each value, and how it looks inside JSON text. */
function scrubItems(secrets) {
  return (secrets ?? [])
    .filter((s) => s && typeof s.value === 'string' && s.value.length >= MIN_SECRET_LENGTH)
    .flatMap(({ name, value }) => {
      const quoted = JSON.stringify(value).slice(1, -1);
      return quoted === value ? [{ name, value }] : [{ name, value }, { name, value: quoted }];
    })
    .sort((a, b) => b.value.length - a.value.length);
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
  const items = scrubItems(secrets);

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
 * Scrub text that arrives in pieces cut at any point. The end of a piece that
 * could be the start of a secret is kept until the next piece shows whether it
 * is; that is never more than the length of a secret, and mostly nothing.
 *
 * @param {{name: string, value: string}[]} secrets
 * @returns {{push: (text: string) => string, flush: () => string}} push returns
 *   what can be shown now, flush what was kept
 */
export function createStreamScrubber(secrets) {
  const scrub = createSecretScrubber(secrets);
  const values = scrubItems(secrets).map((s) => s.value);
  let kept = '';

  // Where the longest end of text that starts a secret begins.
  const startOfPartial = (text) => {
    let at = text.length;
    for (const v of values) {
      for (let i = Math.max(0, text.length - v.length + 1); i < at; i += 1) {
        if (text[i] === v[0] && v.startsWith(text.slice(i))) at = i;
      }
    }
    return at;
  };

  return {
    push(piece) {
      const text = kept + piece;
      let cut = startOfPartial(text);
      // A whole secret across the cut goes out, replaced, in one piece.
      for (const v of values) {
        const at = cut > 0 ? text.lastIndexOf(v, cut - 1) : -1;
        if (at >= 0 && at + v.length > cut) cut = at + v.length;
      }
      kept = text.slice(cut);
      return scrub(text.slice(0, cut));
    },
    flush() {
      const text = scrub(kept);
      kept = '';
      return text;
    },
  };
}

/**
 * Deep-scrub every string inside a JSON-ish value (objects, arrays, primitives).
 * TurnEvents carry nested message content, so scrubbing the top level only
 * would leave the credential inside messages[].content.
 *
 * @param {*} value
 * @param {(text: string) => string} scrub
 * @param {Set<string>} [keep] names of fields to leave as they are
 * @returns {*}
 */
export function scrubDeep(value, scrub, keep) {
  if (typeof value === 'string') return scrub(value);
  if (Array.isArray(value)) return value.map((v) => scrubDeep(v, scrub, keep));
  if (value && typeof value === 'object') {
    const out = {};
    for (const [k, v] of Object.entries(value)) out[scrub(k)] = keep?.has(k) ? v : scrubDeep(v, scrub, keep);
    return out;
  }
  return value;
}
