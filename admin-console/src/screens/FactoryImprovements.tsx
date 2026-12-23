import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useParams } from 'react-router-dom';
import { getImprovement, listImprovements, runImprovementNow } from '~/api/improvements';
import { Badge } from '~/components/ui/badge';

export default function FactoryImprovements() {
  const { id } = useParams<{ id: string }>();
  const factoryId = id || '';
  const qc = useQueryClient();
  const [selected, setSelected] = useState<string>('');
  const { data, isLoading } = useQuery({
    queryKey: ['factory-improvements', factoryId],
    queryFn: () => listImprovements(factoryId),
    enabled: factoryId !== '',
  });
  const detail = useQuery({
    queryKey: ['improvement', selected],
    queryFn: () => getImprovement(selected),
    enabled: selected !== '',
  });
  const runNow = useMutation({
    mutationFn: () => runImprovementNow(factoryId),
    onSuccess: () => { void qc.invalidateQueries({ queryKey: ['factory-improvements', factoryId] }); },
  });
  const items = data?.items ?? [];

  return (
    <>
      <div className="flex items-center justify-between mb-4">
        <h1 className="text-2xl font-semibold">Self-improvement proposals</h1>
        <button
          type="button"
          className="rounded-md border border-border px-3 py-1 text-sm"
          disabled={runNow.isPending}
          onClick={() => runNow.mutate()}
        >
          Run now
        </button>
      </div>
      {isLoading ? <p className="text-muted-foreground">Loading proposals…</p> : (
        <div className="rounded-md border border-border overflow-hidden">
          <table className="w-full text-sm">
            <thead className="bg-muted/50">
              <tr>
                <th className="text-left p-2">ID</th>
                <th className="text-left p-2">Worker</th>
                <th className="text-left p-2">Status</th>
                <th className="text-left p-2">Failures</th>
                <th className="text-left p-2">Decision / PR</th>
              </tr>
            </thead>
            <tbody>
              {items.map((p) => (
                <tr key={p.id} className="border-t border-border cursor-pointer" onClick={() => setSelected(p.id)}>
                  <td className="p-2 font-mono">{p.id}</td>
                  <td className="p-2">{p.worker_slug}</td>
                  <td className="p-2"><Badge variant="secondary">{p.status}</Badge></td>
                  <td className="p-2">{p.failure_count}</td>
                  <td className="p-2">
                    {p.pr_url ? <a href={p.pr_url} className="underline">{p.pr_url}</a> : (p.approval_id ?? '—')}
                  </td>
                </tr>
              ))}
              {items.length === 0 && (
                <tr><td colSpan={5} className="p-4 text-center text-muted-foreground">No proposals yet.</td></tr>
              )}
            </tbody>
          </table>
        </div>
      )}
      {selected && detail.data && (
        <div className="mt-4 rounded-md border border-border p-3 text-sm">
          <h2 className="font-semibold mb-2">{selected}</h2>
          <pre className="whitespace-pre-wrap text-xs">{detail.data.diff_patch || 'No diff attached.'}</pre>
        </div>
      )}
    </>
  );
}
