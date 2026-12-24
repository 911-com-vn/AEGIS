/**
 * F17-Δ11 #125, #131, #132: Duration-matched in-flight feedback & honest copy.
 */
export type FeedbackMode = 'none' | 'disabled' | 'spinner' | 'stage';

export function feedbackModeForDuration(elapsedMs: number): FeedbackMode {
  if (elapsedMs < 100) return 'none';
  if (elapsedMs < 1000) return 'disabled';
  if (elapsedMs < 3000) return 'spinner';
  return 'stage';
}

export const SPINNER_DEFER_MS = 200;
