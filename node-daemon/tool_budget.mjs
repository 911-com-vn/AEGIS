// node-daemon/tool_budget.mjs — Dynamic per-run tool-call budget resolver &
// two-stage soft-wind-down -> hard-kill tracker (Agno + Dify + Orca pattern).
// Zero external dependencies.

export const MIN_TOOL_CALL_BUDGET = 15;
export const HARD_CEILING_READONLY = 120;
export const HARD_CEILING_WRITE = 250;
export const WIND_DOWN_GRACE_CALLS = 5;

function positiveInt(raw) {
  const n = Number(raw);
  if (!Number.isFinite(n) || n <= 0) return 0;
  return Math.floor(n);
}

/**
 * Resolve a run's effective tool-call budget with strict hard ceilings:
 *   1. Gateway dispatch override (`d.max_tool_calls`)
 *   2. Node env override (`AEGIS_MAX_TOOL_CALLS`)
 *   3. Legacy default (`profile === 'readonly' ? 40 : 0`)
 */
export function resolveEffectiveToolBudget({
  dispatchMaxToolCalls = 0,
  envMaxToolCalls = 0,
  profile = '',
} = {}) {
  const isReadonly = String(profile ?? '').trim().toLowerCase() === 'readonly';
  const ceiling = isReadonly ? HARD_CEILING_READONLY : HARD_CEILING_WRITE;

  let chosen = positiveInt(dispatchMaxToolCalls);
  if (chosen === 0) chosen = positiveInt(envMaxToolCalls);
  if (chosen === 0) chosen = isReadonly ? 40 : 0;

  if (chosen === 0) {
    return { maxToolCalls: 0, softToolCalls: 0, hardLimit: 0, ceiling };
  }
  const maxToolCalls = Math.min(ceiling, Math.max(MIN_TOOL_CALL_BUDGET, chosen));
  const softToolCalls = Math.min(maxToolCalls - 1, Math.max(10, Math.floor(maxToolCalls * 0.85)));
  const hardLimit = maxToolCalls + WIND_DOWN_GRACE_CALLS;
  return { maxToolCalls, softToolCalls, hardLimit, ceiling };
}

/**
 * Two-stage tool-call budget tracker:
 *   - soft_warn (once at 85%): emits budget_warning note
 *   - wind_down (at 100%..100%+grace): emits wind_down note without killing immediately
 *   - hard_kill (beyond 100%+grace): trips hard cancel brake
 */
export function createToolBudgetTracker(budget) {
  const maxCalls = Number(budget?.maxToolCalls ?? 0);
  const softCalls = Number(budget?.softToolCalls ?? 0);
  const hardLimit = Number(budget?.hardLimit ?? 0);
  let count = 0;
  let warnedSoft = false;
  let warnedWindDown = false;

  return {
    record() {
      count += 1;
      if (maxCalls <= 0) {
        return { action: 'ok', count, detail: '' };
      }
      if (count > hardLimit) {
        return {
          action: 'hard_kill',
          count,
          detail: `tool call budget exceeded (${count} > ${maxCalls}, grace exhausted)`,
        };
      }
      if (count > maxCalls) {
        if (!warnedWindDown) {
          warnedWindDown = true;
          return {
            action: 'wind_down',
            count,
            detail: `tool call budget reached (${count}/${maxCalls}) — grace wind-down active (${hardLimit - count} left)`,
          };
        }
        return { action: 'ok', count, detail: '' };
      }
      if (softCalls > 0 && count >= softCalls && !warnedSoft) {
        warnedSoft = true;
        return {
          action: 'soft_warn',
          count,
          detail: `tool call soft limit reached (${count}/${maxCalls}) — wind down and emit final output`,
        };
      }
      return { action: 'ok', count, detail: '' };
    },
    count: () => count,
  };
}
