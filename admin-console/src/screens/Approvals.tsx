import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { decideApproval, listApprovals } from '~/api/approvals';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { SecuritySurface } from '~/components/SecuritySurface';
import type { Approval } from '~/api/types';

function RiskBadge({ risk }: { risk: Approval['risk_class'] }) {
  if (risk === 'destructive') return <Badge variant="destructive">{risk}</Badge>;
  if (risk === 'write.shared') return <Badge variant="warning">{risk}</Badge>;
  return <Badge variant="secondary">{risk}</Badge>;
}

function formatJSON(v: unknown) {
  try {
    return JSON.stringify(v);
  } catch {
    return String(v);
  }
}

export default function Approvals() {
  const qc = useQueryClient();
  const { data, isLoading, error } = useQuery({
    queryKey: ['approvals', 'pending'],
    queryFn: () => listApprovals('pending'),
    refetchInterval: 15_000,
  });

  const decide = useMutation({
    mutationFn: ({ id, decision, reason }: { id: string; decision: 'approve' | 'deny'; reason: string }) =>
      decideApproval(id, decision, reason),
    onSuccess: () => qc.invalidateQueries({ queryKey: ['approvals'] }),
  });

  if (isLoading) return <p className="text-muted-foreground">Loading pending approvals…</p>;
  if (error) return <QueryErrorBanner resource="approvals" error={error} />;
  const items = data?.items ?? [];
  if (items.length === 0) return <EmptyState message="No pending approvals." hint="When an agent requests a risky action, it appears here." />;

  return (
    <>
      <h1 className="text-2xl font-semibold mb-4">Pending approvals</h1>
      <SecuritySurface title="Trust-isolated approval queue">
        <div className="rounded-md border border-border overflow-x-auto bg-background">
        <table className="w-full text-sm">
          <thead className="bg-muted/50 text-left">
            <tr>
              <th className="px-3 py-2">ID</th>
              <th className="px-3 py-2">Workspace</th>
              <th className="px-3 py-2">Risk</th>
              <th className="px-3 py-2">Authority chain</th>
              <th className="px-3 py-2">Signed command</th>
              <th className="px-3 py-2 text-right">Decide</th>
            </tr>
          </thead>
          <tbody>
            {items.map((a) => (
              <tr key={a.id} className="border-t">
                <td className="px-3 py-2"><code>{a.id}</code></td>
                <td className="px-3 py-2">{a.workspace_id}</td>
                <td className="px-3 py-2"><RiskBadge risk={a.risk_class} /></td>
                <td className="px-3 py-2 text-xs">{a.authority_chain.join(' → ') || '—'}</td>
                <td className="px-3 py-2"><code className="text-xs">{formatJSON(a.payload)}</code></td>
                <td className="px-3 py-2 text-right space-x-1">
                  <Button
                    size="sm"
                    variant="default"
                    disabled={decide.isPending}
                    onClick={() => decide.mutate({ id: a.id, decision: 'approve', reason: 'admin console approve' })}
                  >
                    Approve
                  </Button>
                  <Button
                    size="sm"
                    variant="destructive"
                    disabled={decide.isPending}
                    onClick={() => decide.mutate({ id: a.id, decision: 'deny', reason: 'admin console deny' })}
                  >
                    Deny
                  </Button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
        </div>
      </SecuritySurface>
    </>
  );
}
