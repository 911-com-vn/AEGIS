import { useState } from 'react';
import { Link } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { listWorkspaces, registerWorkspace } from '~/api/workspaces';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { Badge } from '~/components/ui/badge';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { slugifyWorkspaceName } from '~/lib/wave_p_ui';

const DATASOURCES = ['pg-main', 'mysql-billing', 's3-archive', 'bigquery-warehouse'];

export default function Workspaces() {
  const qc = useQueryClient();
  const { data, isLoading, error: loadError } = useQuery({
    queryKey: ['workspaces'],
    queryFn: listWorkspaces,
  });
  const [form, setForm] = useState({ id: '', display_name: '', datasource_id: DATASOURCES[0] });
  const [idEdited, setIdEdited] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const register = useMutation({
    mutationFn: registerWorkspace,
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['workspaces'] });
      setForm({ id: '', display_name: '', datasource_id: DATASOURCES[0] });
      setIdEdited(false);
      setError(null);
    },
    onError: (e: unknown) => setError(e instanceof Error ? e.message : String(e)),
  });

  function submit() {
    if (!form.id || !form.display_name) {
      setError('id and display_name are required');
      return;
    }
    register.mutate(form);
  }

  if (isLoading) return <p className="text-muted-foreground">Loading workspaces…</p>;
  if (loadError) return <QueryErrorBanner resource="workspaces" error={loadError} />;
  const items = data?.items ?? [];

  return (
    <>
      <h1 className="text-2xl font-semibold mb-4">Workspaces</h1>

      <div className="rounded-md border border-border overflow-hidden mb-6">
        <table className="w-full text-sm">
          <thead className="bg-muted/50 text-left">
            <tr>
              <th className="px-3 py-2">ID</th>
              <th className="px-3 py-2">Display name</th>
              <th className="px-3 py-2">DataSource</th>
              <th className="px-3 py-2 text-right">Apps</th>
            </tr>
          </thead>
          <tbody>
            {items.map((w) => (
              <tr key={w.id} className="border-t">
                <td className="px-3 py-2"><code>{w.id}</code></td>
                <td className="px-3 py-2">{w.display_name}</td>
                <td className="px-3 py-2"><Badge variant="outline">{w.datasource_id}</Badge></td>
                <td className="px-3 py-2 text-right">
                  <Link className="text-primary underline" to={`/admin/workspaces/${w.id}/apps`}>
                    Apps &amp; Data
                  </Link>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

      <div className="rounded-md border border-border p-4 space-y-3 max-w-md">
        <h2 className="text-sm font-semibold">Register workspace</h2>
        <div className="space-y-1">
          <Label htmlFor="ws-id">Workspace ID</Label>
          <Input
            id="ws-id"
            value={form.id}
            onChange={(e) => {
              setIdEdited(true);
              setForm((f) => ({ ...f, id: e.target.value }));
            }}
            placeholder="ws_super_app"
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor="ws-name">Display name</Label>
          <Input
            id="ws-name"
            value={form.display_name}
            onChange={(e) => {
              const display_name = e.target.value;
              setForm((f) => ({
                ...f,
                display_name,
                ...(idEdited ? {} : { id: display_name.trim() ? `ws-${slugifyWorkspaceName(display_name)}` : '' }),
              }));
            }}
            placeholder="Super App"
          />
        </div>
        <div className="space-y-1">
          <Label htmlFor="ws-ds">DataSource</Label>
          <select
            id="ws-ds"
            className="flex h-10 w-full rounded-md border border-border bg-background px-3 text-sm"
            value={form.datasource_id}
            onChange={(e) => setForm((f) => ({ ...f, datasource_id: e.target.value }))}
          >
            {DATASOURCES.map((d) => (
              <option key={d} value={d}>{d}</option>
            ))}
          </select>
        </div>
        {error ? <p className="text-sm text-destructive">{error}</p> : null}
        <Button disabled={register.isPending} onClick={submit}>Register</Button>
      </div>
    </>
  );
}
