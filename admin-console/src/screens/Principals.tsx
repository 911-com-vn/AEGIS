import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { grantFlag, listPrincipals, revokeFlag, suspendPrincipal } from '~/api/principals';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';

export default function Principals() {
  const qc = useQueryClient();
  const { data, isLoading, error } = useQuery({
    queryKey: ['principals'],
    queryFn: listPrincipals,
  });
  const [confirm, setConfirm] = useState<string | null>(null);
  const [flagInput, setFlagInput] = useState<Record<string, string>>({});

  const suspend = useMutation({
    mutationFn: (id: string) => suspendPrincipal(id, 'admin console suspend'),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['principals'] }),
  });
  const grant = useMutation({
    mutationFn: ({ id, flag }: { id: string; flag: string }) => grantFlag(id, flag),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['principals'] }),
  });
  const revoke = useMutation({
    mutationFn: ({ id, flag }: { id: string; flag: string }) => revokeFlag(id, flag),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['principals'] }),
  });

  if (isLoading) return <p className="text-muted-foreground">Loading principals…</p>;
  if (error) return <QueryErrorBanner resource="principals" error={error} />;
  const items = data?.items ?? [];

  return (
    <>
      <h1 className="text-2xl font-semibold mb-4">Principals</h1>
      <div className="rounded-md border border-border overflow-hidden">
        <table className="w-full text-sm">
          <thead className="bg-muted/50 text-left">
            <tr>
              <th className="px-3 py-2">ID</th>
              <th className="px-3 py-2">Kind</th>
              <th className="px-3 py-2">Name</th>
              <th className="px-3 py-2">Flags</th>
              <th className="px-3 py-2 text-right">Actions</th>
            </tr>
          </thead>
          <tbody>
            {items.map((p) => (
              <tr key={p.id} className="border-t">
                <td className="px-3 py-2"><code>{p.id}</code></td>
                <td className="px-3 py-2">{p.kind}</td>
                <td className="px-3 py-2">{p.display_name}</td>
                <td className="px-3 py-2 space-x-1">
                  {p.flags.map((f) => (
                    <span key={f} className="inline-flex items-center gap-1">
                      <Badge variant="secondary">{f}</Badge>
                      <button
                        className="text-xs text-muted-foreground hover:text-destructive"
                        onClick={() => revoke.mutate({ id: p.id, flag: f })}
                      >
                        ✕
                      </button>
                    </span>
                  ))}
                </td>
                <td className="px-3 py-2 text-right space-x-2">
                  <span className="inline-flex items-center gap-1">
                    <Input
                      className="h-8 w-32"
                      placeholder="new-flag"
                      value={flagInput[p.id] ?? ''}
                      onChange={(e) => setFlagInput((s) => ({ ...s, [p.id]: e.target.value }))}
                    />
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={!flagInput[p.id] || grant.isPending}
                      onClick={() => grant.mutate({ id: p.id, flag: flagInput[p.id] })}
                    >
                      Grant
                    </Button>
                  </span>
                  {p.suspended ? (
                    <Badge variant="secondary">suspended</Badge>
                  ) : confirm === p.id ? (
                    <span className="space-x-1">
                      <Button
                        size="sm"
                        variant="destructive"
                        disabled={suspend.isPending}
                        onClick={() => suspend.mutate(p.id)}
                      >
                        Confirm
                      </Button>
                      <Button size="sm" variant="ghost" onClick={() => setConfirm(null)}>
                        Cancel
                      </Button>
                    </span>
                  ) : (
                    <Button size="sm" variant="destructive" onClick={() => setConfirm(p.id)}>
                      Suspend
                    </Button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </>
  );
}
