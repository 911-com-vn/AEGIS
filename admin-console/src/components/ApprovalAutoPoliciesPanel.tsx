import { useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { getApprovalAutoPolicy, setApprovalAutoPolicy } from '~/api/approvals';
import { listPrincipals } from '~/api/principals';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import { t, type Locale } from '~/i18n/messages';

export function ApprovalAutoPoliciesPanel({ locale }: { locale: Locale }) {
  const qc = useQueryClient();
  const principalsQuery = useQuery({
    queryKey: ['principals'],
    queryFn: listPrincipals,
  });

  const agents = (principalsQuery.data?.items ?? []).filter((p) => p.kind === 'agent');

  const policyQueries = useQueries({
    queries: agents.map((agent) => ({
      queryKey: ['approval-auto-policy', agent.id],
      queryFn: () => getApprovalAutoPolicy(agent.id),
    })),
  });

  const toggle = useMutation({
    mutationFn: ({ agentId, autoApprove }: { agentId: string; autoApprove: boolean }) =>
      setApprovalAutoPolicy(agentId, autoApprove),
    onSuccess: (res) => {
      emitToast(`${res.agent_id}: auto_approve=${res.auto_approve}`, 'success');
      void qc.invalidateQueries({ queryKey: ['approval-auto-policy', res.agent_id] });
    },
    onError: (err: unknown) => {
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  if (principalsQuery.isLoading) {
    return <p className="text-muted-foreground text-sm">{t(locale, 'approvals.loading')}</p>;
  }
  if (principalsQuery.error) {
    return <QueryErrorBanner resource="principals" error={principalsQuery.error} />;
  }

  return (
    <div className="space-y-3">
      <div className="rounded-md border border-border bg-muted/30 p-3 text-xs text-muted-foreground">
        <div className="font-medium text-foreground mb-0.5">{t(locale, 'approvals.policies.title')}</div>
        <div>{t(locale, 'approvals.policies.desc')}</div>
      </div>

      {agents.length === 0 ? (
        <EmptyState message={t(locale, 'approvals.policies.empty')} />
      ) : (
        <div className="rounded-md border border-border overflow-x-auto bg-background">
          <table className="w-full text-sm">
            <thead className="bg-muted/50 text-left">
              <tr>
                <th className="px-3 py-2">Agent ID</th>
                <th className="px-3 py-2">Display name</th>
                <th className="px-3 py-2">Policy</th>
                <th className="px-3 py-2">Storage</th>
                <th className="px-3 py-2 text-right">Action</th>
              </tr>
            </thead>
            <tbody>
              {agents.map((agent, idx) => {
                const pq = policyQueries[idx];
                const enabled = Boolean(pq?.data?.auto_approve);
                const storage = pq?.data?.storage ?? '—';
                return (
                  <tr key={agent.id} className="border-t">
                    <td className="px-3 py-2">
                      <code className="text-xs">{agent.id}</code>
                    </td>
                    <td className="px-3 py-2 text-xs">{agent.display_name || '—'}</td>
                    <td className="px-3 py-2">
                      {pq?.isLoading ? (
                        <Badge variant="outline">…</Badge>
                      ) : enabled ? (
                        <Badge variant="success">{t(locale, 'approvals.policies.enabled')}</Badge>
                      ) : (
                        <Badge variant="secondary">{t(locale, 'approvals.policies.disabled')}</Badge>
                      )}
                    </td>
                    <td className="px-3 py-2 text-xs text-muted-foreground">{storage}</td>
                    <td className="px-3 py-2 text-right">
                      <Button
                        size="sm"
                        variant={enabled ? 'outline' : 'default'}
                        disabled={toggle.isPending || pq?.isLoading}
                        onClick={() => toggle.mutate({ agentId: agent.id, autoApprove: !enabled })}
                      >
                        {enabled ? 'Disable' : 'Enable'}
                      </Button>
                    </td>
                  </tr>
                );
              })}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
