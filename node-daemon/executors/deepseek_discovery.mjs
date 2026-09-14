// node-daemon/executors/deepseek_discovery.mjs - discover the VALID model ids
// from the provider instead of carrying a hard-coded model name.
//
// Adopted from Agent Orchestrator (AgentModelCatalog + CatalogFingerprint). The
// failure that motivates it is concrete: "deepseek-v4.1-flash" is a marketing
// name, the API model id is "deepseek-flash", and asking for the former returns
// HTTP 400. A hard-coded table of model names is a list of assumptions that can
// go stale; the provider endpoint is the source of truth.
//
// Discovery is cheap (one GET /models) but not free, so it is cached keyed by a
// FINGERPRINT of (base url + api key). A fingerprint change (a different
// deployment) forces a fresh discovery. Failure to discover does NOT block a
// run: it falls back to the documented default and warns - the same fail-open
// spirit as AO, so a single-node deployment never deadlocks on a model call.

import { createHash } from 'node:crypto';

const DEFAULT_BASE = 'https://api.deepseek.com';

// The documented fallback when nothing can be discovered.
export const DEFAULT_DEEPSEEK_MODEL = 'deepseek-flash';

// Preference order used to pick the default from a discovered catalog.
export const MODEL_PREFERENCE = Object.freeze(['deepseek-flash', 'deepseek-v4-pro']);

// Stable fingerprint of the discovery inputs, so the cache is invalidated only
// when a different deployment points at a different endpoint or key.
export function modelFingerprint({ base, apiKey }) {
  return createHash('sha256').update(String(base || '') + '|' + String(apiKey || '')).digest('hex').slice(0, 20);
}

// A small TTL cache for discovered catalogs. Inject a Clock for deterministic tests.
export function makeModelCache({ now = Date.now, ttlMs = 3600 * 1000 } = {}) {
  const store = new Map();
  return {
    get(key) {
      const hit = store.get(key);
      if (!hit) return null;
      if (now() - hit.at > ttlMs) { store.delete(key); return null; }
      return hit.catalog;
    },
    set(key, catalog) { store.set(key, { catalog, at: now() }); },
  };
}

// Call the provider model list. Returns null on any failure so the caller can
// decide to fail open.
export async function discoverModels({ base, apiKey, fetchImpl = globalThis.fetch }) {
  try {
    const url = String(base || DEFAULT_BASE).replace(/\/$/, '') + '/models';
    const res = await fetchImpl(url, { headers: { 'Authorization': 'Bearer ' + (apiKey || '') } });
    if (!res.ok) return null;
    const body = await res.json();
    const data = Array.isArray(body && body.data) ? body.data : [];
    const models = data.map((m) => m && m.id).filter((x) => typeof x === 'string' && x);
    return models.length ? models : null;
  } catch {
    return null;
  }
}

// Pick a reasonable default: the first model on the documented preference list
// the provider actually offers, else the first entry, else the fallback.
export function pickDefaultModel(catalog) {
  if (Array.isArray(catalog) && catalog.length) {
    for (const pref of MODEL_PREFERENCE) if (catalog.includes(pref)) return pref;
    return catalog[0];
  }
  return DEFAULT_DEEPSEEK_MODEL;
}

// Resolve the model for a run. An explicit env model wins; if we have a
// discovered catalog we validate it against that catalog - catching the
// deepseek-v4.1-flash class early with a warning rather than an HTTP 400 in the
// middle of a run. With no env model we pick the catalog default. On discovery
// failure we fall back and warn.
//
// Returns { model, source, catalog, warning }.
export async function resolveModel({ base, apiKey, envModel, cache, fetchImpl = globalThis.fetch }) {
  const key = modelFingerprint({ base, apiKey });
  let catalog = cache ? cache.get(key) : null;
  if (!catalog) {
    catalog = await discoverModels({ base, apiKey, fetchImpl });
    if (catalog && cache) cache.set(key, catalog);
  }
  let warning = null;
  if (envModel) {
    if (catalog && !catalog.includes(envModel)) {
      warning = 'model "' + envModel + '" is not in the discovered catalog [' + catalog.join(', ') + ']; it is likely a marketing name the API will reject with HTTP 400';
    }
    return { model: envModel, source: 'env', catalog, warning };
  }
  if (catalog) {
    const model = pickDefaultModel(catalog);
    return { model, source: 'discovered', catalog, warning };
  }
  return {
    model: DEFAULT_DEEPSEEK_MODEL,
    source: 'fallback',
    catalog: null,
    warning: 'could not discover DeepSeek models; using fallback "' + DEFAULT_DEEPSEEK_MODEL + '"',
  };
}
