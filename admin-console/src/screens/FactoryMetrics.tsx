import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useParams } from 'react-router-dom';
import { getFactoryMetrics } from '~/api/metrics';
import { Badge } from '~/components/ui/badge';
import { ChartSize } from '~/components/ChartSize';
import { computeFunnelStages } from '~/components/charts/WaveGCharts';
import { computeTrendBaseline } from '~/components/charts/WaveOCharts';

const GROUPS = [
  'spend', 'efficiency', 'productivity', 'scorers', 'autonomy', 'adoption', 'self_improvement',
] as const;

type Group = (typeof GROUPS)[number];

export function display(value: unknown): string {
  if (value === null || value === undefined) return '—';
  if (typeof value === 'number') return Number.isFinite(value) ? String(value) : '—';
  if (typeof value === 'boolean') return value ? 'yes' : 'no';
  if (typeof value === 'string') return value;
  return JSON.stringify(value);
}

export default function FactoryMetrics() {
  const { id } = useParams<{ id: string }>();
  const factoryId = id || '';
  const [days, setDays] = useState(30);
  const [group, setGroup] = useState<Group>('spend');
  const { data, isLoading, error } = useQuery({
    queryKey: ['factory-metrics', factoryId, days],
    queryFn: () => getFactoryMetrics(factoryId, days),
    enabled: factoryId !== '',
  });

  if (isLoading) return <p className="text-muted-foreground">Loading metrics…</p>;
  if (error || !data) return <p className="text-destructive">Unable to load metrics.</p>;

  const section = data[group] as Record<string, unknown> | undefined;
  const notes = data.coverage?.notes ?? [];
  const numericEntries = Object.entries(section ?? {}).filter(
    (entry): entry is [string, number] => typeof entry[1] === 'number' && Number.isFinite(entry[1]),
  );
  const funnelStages = computeFunnelStages(
    numericEntries.slice(0, 5).map(([label, count]) => ({ label, count })),
  );
  const trendPoints = computeTrendBaseline(
    numericEntries.map(([, v]) => v),
    100,
  );

  return (
    <>
      <div className="flex items-center justify-between mb-4">
        <h1 className="text-2xl font-semibold">Factory metrics</h1>
        <div className="flex gap-2">
          {[7, 30, 90].map((d) => (
            <Badge key={d} variant={days === d ? 'default' : 'secondary'} className="cursor-pointer" onClick={() => setDays(d)}>
              {d} days
            </Badge>
          ))}
        </div>
      </div>
      <div className="flex flex-wrap gap-2 mb-4">
        {GROUPS.map((g) => (
          <Badge key={g} variant={group === g ? 'default' : 'secondary'} className="cursor-pointer" onClick={() => setGroup(g)}>
            {g.replace('_', ' ')}
          </Badge>
        ))}
      </div>
      {funnelStages.length > 0 ? (
        <div data-slot="metrics-visual-strip" className="mb-4 rounded-md border border-border p-3 space-y-1.5">
          {funnelStages.map((s, idx) => (
            <div key={s.label} className="flex items-center gap-2 text-xs">
              <span className="w-40 truncate text-muted-foreground">{s.label}</span>
              <div className="flex-1 h-2 bg-muted rounded overflow-hidden">
                <div
                  className={trendPoints[idx]?.breachesSla ? 'h-full bg-destructive' : 'h-full bg-primary'}
                  style={{ width: `${Math.max(4, Math.round(s.ratio * 100))}%` }}
                />
              </div>
              <span className="font-mono text-[11px]">{s.count}</span>
            </div>
          ))}
        </div>
      ) : null}
      <ChartSize className="rounded-md border border-border overflow-x-auto">
        {() => (
        <table className="w-full text-sm">
          <thead className="bg-muted/50">
            <tr><th className="text-left p-2">Metric</th><th className="text-left p-2">Value</th></tr>
          </thead>
          <tbody>
            {Object.entries(section ?? {}).map(([key, value]) => (
              <tr key={key} className="border-t border-border">
                <td className="p-2 font-medium">{key}</td>
                <td className="p-2">{display(value)}</td>
              </tr>
            ))}
          </tbody>
        </table>
        )}
      </ChartSize>
      {notes.length > 0 && (
        <p className="mt-3 text-xs text-muted-foreground">Coverage: {notes.join(', ')}</p>
      )}
    </>
  );
}
