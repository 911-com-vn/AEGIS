import { Link, useParams } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { getRun, runStreamURL } from '~/api/runs';
import { EventStream } from '~/components/EventStream';

export default function RunDetail() {
  const { id = '' } = useParams();
  const { data, isLoading, error } = useQuery({
    queryKey: ['run', id],
    queryFn: () => getRun(id),
    refetchInterval: 5_000,
  });
  return (
    <div className="space-y-4">
      <div>
        <Link to="/admin/runs" className="text-sm text-muted-foreground underline">← Runs</Link>
        <h1 className="text-2xl font-semibold mt-1">Run <code>{id}</code></h1>
      </div>
      {isLoading ? <p className="text-muted-foreground">Loading…</p> : null}
      {error ? <p className="text-destructive">Failed: {String(error)}</p> : null}
      {data ? (
        <div className="rounded-md border border-border p-4 text-sm space-y-1">
          <div><span className="text-muted-foreground">Workspace:</span> {data.workspace_id}</div>
          <div><span className="text-muted-foreground">Status:</span> {data.status}</div>
          <div><span className="text-muted-foreground">Lane:</span> {data.lane}</div>
          <div><span className="text-muted-foreground">Started:</span> {new Date(data.created_at).toLocaleString()}</div>
        </div>
      ) : null}
      <div>
        <h2 className="text-sm font-semibold mb-2">Event stream</h2>
        <EventStream url={runStreamURL(id)} />
      </div>
    </div>
  );
}
