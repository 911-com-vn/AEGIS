// F12 D7: interceptor registry. Resolves a vetted hook id from the
// centralized policy against a local allowlist. Unknown ids are logged
// and DROPPED, never executed. Args are passed via execFile argv, never
// via a shell (no command: keys — ADR-0003 anti-principle).

// allowlist of vetted hook ids the node is permitted to run.
const ALLOWLIST = new Set(['scan-secret', 'record-tool', 'cancel-on-deny']);

/**
 * Resolve a policy hook to an executable spec, or null if the id is not
 * allowlisted (logged and dropped).
 * @param {{id:string,event:string,hook:string,args?:string[],workspaces?:string[]}} spec
 * @returns {{id:string,event:string,command:string,args:string[]}|null}
 */
export function resolveHook(spec) {
  if (!spec || typeof spec !== 'object') return null;
  if (!ALLOWLIST.has(spec.hook)) {
    console.warn(`[interceptor] dropping unknown hook id "${spec.hook}" (not allowlisted)`);
    return null;
  }
  return {
    id: spec.id,
    event: spec.event,
    command: spec.hook,
    args: Array.isArray(spec.args) ? spec.args : [],
  };
}

/**
 * Apply a full policy: return the list of resolvable hooks (unknown ids
 * dropped). Never throws.
 * @param {{version:number,hooks:Array}} policy
 * @returns {Array}
 */
export function applyPolicy(policy) {
  if (!policy || !Array.isArray(policy.hooks)) return [];
  return policy.hooks.map(resolveHook).filter(Boolean);
}
