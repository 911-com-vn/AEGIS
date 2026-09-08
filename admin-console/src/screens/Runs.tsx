import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { listRuns } from '~/api/runs';
import { Badge } from '~/components/ui/badge';
import { EmptyState } from '~/components/EmptyState';
import type { RunStatus } from '~/api/types';

function StatusBadge({ status }: { status: RunStatus }) {
  switch (status) {
    case 'PENDING':
    case 'QUEUED':
      return <Badge variant="secondary">{status}</Badge>;
    case 'RUNNING':
      return <Badge variant="warning">{status}</Badge>;
    case 'DONE':
      return <Badge variant="success">{status}</Badge>;
    case 'ERROR':
      return <Badge variant="destructive">ERROR</Badge>;
    case 'CANCELLED':
      return <Badge variant="outline">CANCELLED</Badge>;
    default:
      return <Badge variant="outline">{status}</Badge>;
  }
}

export default function Runs() {
  const { data, isLoading } = useQuery({
    queryKey: ['runs'],
    queryFn: listRuns,
    refetchInterval: 10_000,
  });
  if (isLoading) return <p className="text-muted-foreground">Loading runs…</p>;
  const items = data?.items ?? [];
  if (items.length === 0) return <EmptyState message="No runs yet." hint="POST /api/v1/runs to dispatch a run; it appears here." />;
  return (
    <>
      <h1 className="text-2xl font-semibold mb-4">Runs</h1>
      <div className="rounded-md border border-border overflow-hidden">
        <table className="w-full text-sm">
          <thead className="bg-muted/50 text-left">
            <tr>
              <th className="px-3 py-2">ID</th>
              <th className="px-3 py-2">Workspace</th>
              <th className="px-3 py-2">Status</th>
              <th className="px-3 py-2">Lane</th>
              <th className="px-3 py-2">Prompt</th>
              <th className="px-3 py-2">Created</th>
            </tr>
          </thead>
          <tbody>
            {items.map((r) => (
              <tr key={r.id} className="border-t hover:bg-muted/30">
                <td className="px-3 py-2"><Link className="text-primary underline" to={`/admin/runs/${r.id}`}><code>{r.id}</code></Link></td>
                <td className="px-3 py-2">{r.workspace_id}</td>
                <td className="px-3 py-2"><StatusBadge status={r.status} /></td>
                <td className="px-3 py-2"><Badge variant="outline">{r.lane}</Badge></td>
                <td className="px-3 py-2 truncate max-w-md">{r.prompt_preview}</td>
                <td className="px-3 py-2 text-xs text-muted-foreground">{new Date(r.created_at).toLocaleString()}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}
