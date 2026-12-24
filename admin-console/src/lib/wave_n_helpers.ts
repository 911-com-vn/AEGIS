// admin-console/src/lib/wave_n_helpers.ts — F17-Δ24 #358 attention icon state & #377 effect boundary.

export type AttentionIconState = 'idle' | 'running' | 'needs-you' | 'error';

export function resolveAttentionIconState(input: {
  errors: number;
  approvals: number;
  activeRuns: number;
}): AttentionIconState {
  if (input.errors > 0) return 'error';
  if (input.approvals > 0) return 'needs-you';
  if (input.activeRuns > 0) return 'running';
  return 'idle';
}

export type EffectResult<T> = { ok: true; value: T } | { ok: false; error: string };

export async function runEffectBoundary<T>(fn: () => Promise<T>): Promise<EffectResult<T>> {
  try {
    return { ok: true, value: await fn() };
  } catch (err) {
    return { ok: false, error: err instanceof Error ? err.message : String(err) };
  }
}
