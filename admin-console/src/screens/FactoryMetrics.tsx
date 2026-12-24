import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { useParams } from 'react-router-dom';
import { getFactoryMetrics } from '~/api/metrics';
import { Badge } from '~/components/ui/badge';
import { ChartSize } from '~/components/ChartSize';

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
