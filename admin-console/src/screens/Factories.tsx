import { Link } from 'react-router-dom';
import { useQuery } from '@tanstack/react-query';
import { api, apiFetch } from '~/api/client';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';

interface FactorySummary {
  id: string;
  name?: string;
  slug?: string;
  workspace_id?: string;
  active_definition_id?: string | null;
}

async function listFactories(): Promise<{ items: FactorySummary[] }> {
  return apiFetch<{ items: FactorySummary[] }>(api('/factories'));
}

export default function Factories() {
  const { data, isLoading, error } = useQuery({
    queryKey: ['factories'],
    queryFn: listFactories,
  });

  if (isLoading) return <p className="text-muted-foreground">Loading factories…</p>;
  if (error) return <QueryErrorBanner resource="factories" error={error} />;

  const items = data?.items ?? [];
  if (items.length === 0) {
    return (
      <>
        <h1 className="text-2xl font-semibold mb-4">Factories</h1>
        <EmptyState
          message="No factories registered yet."
          hint="POST /api/v1/factories or run `aegis factory apply` to register a Software Factory."
        />
      </>
    );
  }

  return (
    <>
      <h1 className="text-2xl font-semibold mb-4">Factories</h1>
      <div className="rounded-md border border-border overflow-hidden">
        <table className="w-full text-sm">
          <thead className="bg-muted/50 text-left">
            <tr>
              <th className="px-3 py-2">ID</th>
              <th className="px-3 py-2">Name</th>
              <th className="px-3 py-2">Workspace</th>
              <th className="px-3 py-2 text-right">Views</th>
            </tr>
          </thead>
          <tbody>
            {items.map((f) => (
              <tr key={f.id} className="border-t">
                <td className="px-3 py-2"><code>{f.id}</code></td>
                <td className="px-3 py-2">{f.name ?? f.slug ?? '—'}</td>
                <td className="px-3 py-2">{f.workspace_id ?? '—'}</td>
                <td className="px-3 py-2 text-right space-x-3">
                  <Link className="text-primary underline" to={`/admin/factories/${f.id}/metrics`}>
                    Metrics
                  </Link>
                  <Link className="text-primary underline" to={`/admin/factories/${f.id}/improvements`}>
                    Improvements
                  </Link>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}
