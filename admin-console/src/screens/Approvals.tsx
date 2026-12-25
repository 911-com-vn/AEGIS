import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { decideApproval, listApprovals } from '~/api/approvals';
import { api, apiFetch } from '~/api/client';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { SecuritySurface } from '~/components/SecuritySurface';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { UiBlockClosedRow } from '~/components/UiBlockCard';
import { emitToast } from '~/components/ToastHost';
import { extractSecurityWarning } from '~/lib/security_warning';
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

interface PermissionOption {
  optionId?: string;
  name?: string;
  label?: string;
  kind?: string;
}

export default function Approvals() {
  const qc = useQueryClient();
  const [confirmDenyId, setConfirmDenyId] = useState<string | null>(null);
  const [selectedOptions, setSelectedOptions] = useState<Record<string, string>>({});
  const [recentClosed, setRecentClosed] = useState<Array<{ id: string; decision: string }>>([]);

  const { data, isLoading, error } = useQuery({
    queryKey: ['approvals', 'pending'],
    queryFn: () => listApprovals('pending'),
    refetchInterval: 15_000,
  });

  const decide = useMutation({
    mutationFn: ({
      id,
      decision,
      reason,
      optionId,
    }: {
      id: string;
      decision: 'approve' | 'deny';
      reason: string;
      optionId?: string;
    }) => {
      if (optionId) {
        return apiFetch<Approval>(api(`/approvals/${id}/decision`), {
          method: 'POST',
          body: JSON.stringify({ decision, reason, option_id: optionId }),
        });
      }
      return decideApproval(id, decision, reason);
    },
    onSuccess: (_res, vars) => {
      setConfirmDenyId(null);
      setRecentClosed((prev) => [{ id: vars.id, decision: vars.decision }, ...prev].slice(0, 4));
      emitToast(`Approval ${vars.id} ${vars.decision}d`, 'success');
      void qc.invalidateQueries({ queryKey: ['approvals'] });
    },
  });

  if (isLoading) return <p className="text-muted-foreground">Loading pending approvals…</p>;
  if (error) return <QueryErrorBanner resource="approvals" error={error} />;
  const items = data?.items ?? [];
  if (items.length === 0) {
    return (
      <div className="space-y-3">
        {recentClosed.length > 0 ? (
          <div className="flex flex-wrap gap-1.5">
            {recentClosed.map((c) => (
              <UiBlockClosedRow key={c.id} title={c.id} answer={c.decision} />
            ))}
          </div>
        ) : null}
        <EmptyState message="No pending approvals." hint="When an agent requests a risky action, it appears here." />
      </div>
    );
  }

  return (
    <>
      <h1 className="text-2xl font-semibold mb-4">Pending approvals</h1>
      {recentClosed.length > 0 ? (
        <div className="mb-3 flex flex-wrap gap-1.5">
          {recentClosed.map((c) => (
            <UiBlockClosedRow key={c.id} title={c.id} answer={c.decision} />
          ))}
        </div>
      ) : null}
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
            {items.map((a) => {
              const options = Array.isArray((a.payload as { options?: unknown })?.options)
                ? ((a.payload as { options?: PermissionOption[] }).options ?? [])
                : [];
              const securityWarning = extractSecurityWarning(options);
              const chosenOptionId = selectedOptions[a.id] || options[0]?.optionId || '';
              return (
                <tr key={a.id} className="border-t">
                  <td className="px-3 py-2"><code>{a.id}</code></td>
                  <td className="px-3 py-2">{a.workspace_id}</td>
                  <td className="px-3 py-2"><RiskBadge risk={a.risk_class} /></td>
                  <td className="px-3 py-2 text-xs">{a.authority_chain.join(' → ') || '—'}</td>
                  <td className="px-3 py-2 space-y-1">
                    <code className="text-xs block">{formatJSON(a.payload)}</code>
                    {securityWarning ? (
                      <div className="rounded border border-destructive/40 bg-destructive/10 px-2 py-1 text-[11px] text-destructive">
                        {securityWarning}
                      </div>
                    ) : null}
                    {options.length > 0 ? (
                      <select
                        aria-label={`Permission option for ${a.id}`}
                        className="mt-1 rounded border border-border bg-background px-2 py-1 text-xs"
                        value={chosenOptionId}
                        onChange={(e) =>
                          setSelectedOptions((prev) => ({ ...prev, [a.id]: e.target.value }))
                        }
                      >
                        {options.map((opt, idx) => (
                          <option key={opt.optionId || idx} value={opt.optionId || ''}>
                            {opt.name || opt.label || opt.optionId || `Option ${idx + 1}`}
                          </option>
                        ))}
                      </select>
                    ) : null}
                  </td>
                  <td className="px-3 py-2 text-right space-x-1">
                    <Button
                      size="sm"
                      variant="default"
                      disabled={decide.isPending}
                      onClick={() =>
                        decide.mutate({
                          id: a.id,
                          decision: 'approve',
                          reason: 'admin console approve',
                          ...(chosenOptionId ? { optionId: chosenOptionId } : {}),
                        })
                      }
                    >
                      Approve
                    </Button>
                    <Button
                      size="sm"
                      variant="destructive"
                      disabled={decide.isPending}
                      onClick={() => {
                        if (a.risk_class === 'destructive') {
                          setConfirmDenyId(a.id);
                        } else {
                          decide.mutate({
                            id: a.id,
                            decision: 'deny',
                            reason: 'admin console deny',
                            ...(chosenOptionId ? { optionId: chosenOptionId } : {}),
                          });
                        }
                      }}
                    >
                      Deny
                    </Button>
                  </td>
                </tr>
              );
            })}
          </tbody>
        </table>
        </div>
      </SecuritySurface>
      <ConfirmDialog
        open={confirmDenyId !== null}
        title="Deny destructive approval?"
        description={`Confirm denying approval ${confirmDenyId ?? ''}. The requesting agent run will be blocked or cancelled.`}
        confirmLabel="Confirm deny"
        destructive
        onCancel={() => setConfirmDenyId(null)}
        onConfirm={() => {
          if (!confirmDenyId) return;
          const opt = selectedOptions[confirmDenyId];
          decide.mutate({
            id: confirmDenyId,
            decision: 'deny',
            reason: 'admin console deny',
            ...(opt ? { optionId: opt } : {}),
          });
        }}
      />
    </>
  );
}
