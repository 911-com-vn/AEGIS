import { useEffect, useState } from 'react';

/**
 * F17-Δ16 #211: DelayedLoadingStatus (Orca pattern) — avoids spinner flicker
 * on fast responses (< delayMs) and keeps spacing calm.
 */
export function DelayedLoadingStatus({
  loading,
  label = 'Loading…',
  delayMs = 200,
}: {
  loading: boolean;
  label?: string;
  delayMs?: number;
}) {
  const [show, setShow] = useState(false);

  useEffect(() => {
    if (!loading) {
      setShow(false);
      return;
    }
    const timer = window.setTimeout(() => setShow(true), delayMs);
    return () => window.clearTimeout(timer);
  }, [loading, delayMs]);

  if (!loading || !show) return null;
  return (
    <span role="status" className="inline-flex items-center gap-1.5 text-xs text-muted-foreground">
      <span className="h-3 w-3 rounded-full border-2 border-border border-t-primary animate-spin" />
      <span>{label}</span>
    </span>
  );
}
