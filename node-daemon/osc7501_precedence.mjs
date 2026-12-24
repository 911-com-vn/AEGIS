// node-daemon/osc7501_precedence.mjs — F17-Δ8 #51:
// Hook vs OSC 7501 program-status precedence (adapted from Orca
// `agent-hooks/README.md` & `hook-precedence.ts`).

export const HOOK_SILENCE_FALLBACK_MS = 2 * 60 * 1000;

export function resolveStatusPrecedence({ hookState, hookTs, oscState, oscTs, now = Date.now() }) {
  if (hookState && (!oscState || now - hookTs < HOOK_SILENCE_FALLBACK_MS || oscTs <= hookTs)) {
    return { source: 'hook', state: hookState, ts: hookTs };
  }
  if (oscState) {
    return { source: 'osc7501', state: oscState, ts: oscTs };
  }
  return { source: 'none', state: 'unknown', ts: 0 };
}
