import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { searchAudit } from '~/api/audit';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';

function OutcomeBadge({ o }: { o: 'ok' | 'deny' | 'error' }) {
  if (o === 'ok') return <Badge variant="success">ok</Badge>;
  if (o === 'deny') return <Badge variant="warning">deny</Badge>;
  return <Badge variant="destructive">error</Badge>;
}

export default function Audit() {
  const [q, setQ] = useState({ q: '', actor: '', workspace: '', since: '', until: '' });
  const [submitted, setSubmitted] = useState(q);
  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: ['audit', submitted],
    queryFn: () => searchAudit(submitted),
  });
  function search() {
    const same =
      q.q === submitted.q &&
      q.actor === submitted.actor &&
      q.workspace === submitted.workspace &&
      q.since === submitted.since &&
      q.until === submitted.until;
    if (same) {
      void refetch();
    } else {
      setSubmitted({ ...q });
    }
  }
  const items = data?.items ?? [];
  return (
    <>
      <h1 className="text-2xl font-semibold mb-4">Audit</h1>
      <div className="rounded-md border border-border p-4 grid grid-cols-1 md:grid-cols-6 gap-2 items-end mb-4">
        <div className="md:col-span-2">
          <label className="block text-xs text-muted-foreground mb-1">Query</label>
          <Input value={q.q} onChange={(e) => setQ((s) => ({ ...s, q: e.target.value }))} placeholder="any text" />
        </div>
        <div>
          <label className="block text-xs text-muted-foreground mb-1">Actor</label>
          <Input value={q.actor} onChange={(e) => setQ((s) => ({ ...s, actor: e.target.value }))} placeholder="usr_…" />
        </div>
        <div>
          <label className="block text-xs text-muted-foreground mb-1">Workspace</label>
          <Input value={q.workspace} onChange={(e) => setQ((s) => ({ ...s, workspace: e.target.value }))} placeholder="ws_…" />
        </div>
        <div>
          <label className="block text-xs text-muted-foreground mb-1">Since</label>
          <Input type="datetime-local" value={q.since} onChange={(e) => setQ((s) => ({ ...s, since: e.target.value }))} />
        </div>
        <Button onClick={search} disabled={isFetching}>Search</Button>
      </div>

      {isLoading ? <p className="text-muted-foreground">Loading…</p> : null}
      {error ? <div className="mb-4"><QueryErrorBanner resource="audit events" error={error} /></div> : null}
      {!isLoading && !error && items.length === 0 ? <EmptyState message="No matching events." /> : null}

      <div className="rounded-md border border-border overflow-hidden">
        <table className="w-full text-sm">
          <thead className="bg-muted/50 text-left">
            <tr>
              <th className="px-3 py-2">When</th>
              <th className="px-3 py-2">Actor</th>
              <th className="px-3 py-2">Workspace</th>
              <th className="px-3 py-2">Action</th>
              <th className="px-3 py-2">Outcome</th>
              <th className="px-3 py-2">Detail</th>
            </tr>
          </thead>
          <tbody>
            {items.map((e) => (
              <tr key={e.id} className="border-t">
                <td className="px-3 py-2 text-xs text-muted-foreground">{new Date(e.ts).toLocaleString()}</td>
                <td className="px-3 py-2"><code>{e.principal_id}</code></td>
                <td className="px-3 py-2">{e.workspace_id}</td>
                <td className="px-3 py-2"><code className="text-xs">{e.action}</code></td>
                <td className="px-3 py-2"><OutcomeBadge o={e.outcome} /></td>
                <td className="px-3 py-2 text-xs text-muted-foreground">{e.detail ?? '—'}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}
