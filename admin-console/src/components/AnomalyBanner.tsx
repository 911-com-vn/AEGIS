import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { getSystemAnomalies, type AnomalyReport } from '~/api/anomalies';

export function AnomalyBanner() {
  const [expanded, setExpanded] = useState(false);
  const { data } = useQuery<AnomalyReport>({
    queryKey: ['system-anomalies'],
    queryFn: getSystemAnomalies,
    refetchInterval: 60_000,
    retry: false,
    staleTime: 30_000,
  });

  if (!data || data.count <= 0) return null;

  const isCritical = data.severity === 'critical';
  const containerCls = isCritical
    ? 'mb-4 rounded-lg border border-destructive/50 bg-destructive/10 px-4 py-3 text-sm text-destructive'
    : 'mb-4 rounded-lg border border-amber-500/50 bg-amber-500/10 px-4 py-3 text-sm text-amber-700 dark:text-amber-300';

  return (
    <div role="status" aria-live="polite" className={containerCls} data-testid="anomaly-banner">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="font-medium">
          {isCritical ? 'Critical fleet alert' : 'Fleet health warning'}: {data.count}{' '}
          active {data.count === 1 ? 'anomaly' : 'anomalies'} detected
        </div>
        <button
          type="button"
          onClick={() => setExpanded((v) => !v)}
          className="text-xs font-medium underline underline-offset-2 hover:opacity-80"
        >
          {expanded ? 'Hide details' : 'View details'}
        </button>
      </div>
      {expanded && (
        <ul className="mt-2 space-y-1.5 border-t border-current/20 pt-2 text-xs">
          {data.items.map((item, idx) => (
            <li key={`${item.kind}-${idx}`} className="flex flex-wrap items-baseline justify-between gap-2">
              <div>
                <span className="font-semibold uppercase tracking-wide">[{item.severity}]</span>{' '}
                <span className="font-medium">{item.title}</span>
                {item.detail ? <span className="opacity-85"> — {item.detail}</span> : null}
              </div>
              {item.link && (
                <Link to={item.link} className="shrink-0 underline underline-offset-2 hover:opacity-80">
                  Inspect
                </Link>
              )}
            </li>
          ))}
        </ul>
      )}
    </div>
  );
}
