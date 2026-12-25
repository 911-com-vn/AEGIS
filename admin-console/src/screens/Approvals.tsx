import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { decideApproval, listApprovals, normalizeApproval } from '~/api/approvals';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { EmptyState } from '~/components/EmptyState';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { SecuritySurface } from '~/components/SecuritySurface';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { UiBlockClosedRow } from '~/components/UiBlockCard';
import { emitToast } from '~/components/ToastHost';
import { extractSecurityWarning } from '~/lib/security_warning';
import type { Approval, ApprovalState } from '~/api/types';

type ApprovalFilter = ApprovalState | 'all';

function RiskBadge({ risk }: { risk: Approval['risk_class'] }) {
  if (risk === 'destructive') return <Badge variant="destructive">{risk}</Badge>;
  if (risk === 'write.shared') return <Badge variant="warning">{risk}</Badge>;
  return <Badge variant="secondary">{risk}</Badge>;
}

function StateBadge({ state }: { state: Approval['state'] }) {
  if (state === 'approved') return <Badge variant="success">approved</Badge>;
  if (state === 'denied') return <Badge variant="destructive">denied</Badge>;
  if (state === 'expired') return <Badge variant="outline">expired</Badge>;
  return <Badge variant="warning">pending</Badge>;
}

function formatJSON(v: unknown) {
  try {
    return JSON.stringify(v);
  } catch {
    return String(v);
  }
}

function formatTimestamp(iso?: string): string {
  if (!iso || iso.startsWith('0001-01-01')) return '—';
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return '—';
  return new Date(ms).toLocaleString();
}

interface PermissionOption {
  optionId?: string;
  name?: string;
  label?: string;
  kind?: string;
}

const FILTER_OPTIONS: Array<{ value: ApprovalFilter; label: string }> = [
  { value: 'pending', label: 'Pending' },
  { value: 'approved', label: 'Approved' },
  { value: 'denied', label: 'Denied' },
  { value: 'expired', label: 'Expired' },
  { value: 'all', label: 'All' },
];

export default function Approvals() {
  const qc = useQueryClient();
  const [stateFilter, setStateFilter] = useState<ApprovalFilter>('pending');
  const [confirmDenyId, setConfirmDenyId] = useState<string | null>(null);
  const [selectedOptions, setSelectedOptions] = useState<Record<string, string>>({});
  const [reasons, setReasons] = useState<Record<string, string>>({});
  const [recentClosed, setRecentClosed] = useState<Array<{ id: string; decision: string }>>([]);

  const { data, isLoading, error } = useQuery({
    queryKey: ['approvals', stateFilter],
    queryFn: () => listApprovals(stateFilter === 'all' ? undefined : stateFilter),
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
    }) => decideApproval(id, decision, reason, optionId),
    onSuccess: (_res, vars) => {
      setConfirmDenyId(null);
      setRecentClosed((prev) => [{ id: vars.id, decision: vars.decision }, ...prev].slice(0, 4));
      emitToast(`Approval ${vars.id} ${vars.decision}d`, 'success');
      void qc.invalidateQueries({ queryKey: ['approvals'] });
      void qc.invalidateQueries({ queryKey: ['attention'] });
    },
    onError: (err: unknown) => {
      setConfirmDenyId(null);
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const rawItems = data?.items ?? [];
  // Normalize defensively in case unit tests mock listApprovals directly with raw objects.
  const items: Approval[] = rawItems.map((item) =>
    normalizeApproval(item as unknown as Record<string, unknown>),
  );

  const filterBar = (
    <div className="flex flex-wrap items-center justify-between gap-2 mb-4">
      <h1 className="text-2xl font-semibold">
        {stateFilter === 'pending' ? 'Pending approvals' : 'Approvals'}
      </h1>
      <div className="flex flex-wrap items-center gap-1.5" role="tablist" aria-label="Approval state filter">
        {FILTER_OPTIONS.map((opt) => (
          <button
            key={opt.value}
            type="button"
            role="tab"
            aria-selected={stateFilter === opt.value}
            onClick={() => setStateFilter(opt.value)}
            className={`rounded-md border px-2.5 py-1 text-xs ${
              stateFilter === opt.value
                ? 'border-primary bg-muted font-medium'
                : 'border-border text-muted-foreground hover:bg-muted/50'
            }`}
          >
            {opt.label}
          </button>
        ))}
      </div>
    </div>
  );

  if (isLoading) {
    return (
      <p className="text-muted-foreground">
        Loading {stateFilter === 'pending' ? 'pending ' : ''}approvals…
      </p>
    );
  }
  if (error) {
    return (
      <div>
        {filterBar}
        <QueryErrorBanner resource="approvals" error={error} />
      </div>
    );
  }

  if (items.length === 0) {
    return (
      <div className="space-y-3">
        {filterBar}
        {recentClosed.length > 0 ? (
          <div className="flex flex-wrap gap-1.5">
            {recentClosed.map((c) => (
              <UiBlockClosedRow key={c.id} title={c.id} answer={c.decision} />
            ))}
          </div>
        ) : null}
        <EmptyState
          message={
            stateFilter === 'pending'
              ? 'No pending approvals.'
              : `No ${stateFilter === 'all' ? '' : `${stateFilter} `}approvals found.`
          }
          hint="When an agent or Software Factory gate requests approval, it appears here."
        />
      </div>
    );
  }

  return (
    <>
      {filterBar}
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
                <th className="px-3 py-2">Signed command / Request</th>
                <th className="px-3 py-2 text-right">Decide</th>
              </tr>
            </thead>
            <tbody>
              {items.map((a) => {
                const payload = a.payload ?? {};
                const options = Array.isArray((payload as { options?: unknown }).options)
                  ? ((payload as { options?: PermissionOption[] }).options ?? [])
                  : [];
                const securityWarning = extractSecurityWarning(options);
                const chosenOptionId = selectedOptions[a.id] || options[0]?.optionId || '';
                const chain = Array.isArray(a.authority_chain) ? a.authority_chain : [];
                const gatePrompt =
                  typeof payload.prompt === 'string' && payload.prompt.trim()
                    ? payload.prompt.trim()
                    : null;
                const gateName =
                  typeof payload.gate === 'string' && payload.gate.trim()
                    ? payload.gate.trim()
                    : null;
                const stageName =
                  typeof payload.stage === 'string' && payload.stage.trim()
                    ? payload.stage.trim()
                    : null;
                const workItemId =
                  typeof payload.work_item_id === 'string' && payload.work_item_id.trim()
                    ? payload.work_item_id.trim()
                    : null;
                const isPending = a.state === 'pending';

                return (
                  <tr key={a.id} className="border-t align-top">
                    <td className="px-3 py-2 space-y-1">
                      <code className="block text-xs">{a.id}</code>
                      <div className="flex flex-wrap gap-1">
                        <StateBadge state={a.state} />
                        {a.action ? <Badge variant="outline">{a.action}</Badge> : null}
                      </div>
                      <div className="text-[11px] text-muted-foreground">
                        Expires: {formatTimestamp(a.expires_at)}
                      </div>
                    </td>
                    <td className="px-3 py-2">{a.workspace_id || '—'}</td>
                    <td className="px-3 py-2">
                      <RiskBadge risk={a.risk_class} />
                    </td>
                    <td className="px-3 py-2 text-xs">{chain.join(' → ') || '—'}</td>
                    <td className="px-3 py-2 space-y-1.5 max-w-sm">
                      {gatePrompt ? (
                        <div className="rounded border border-border bg-muted/30 p-2 text-xs space-y-1">
                          <div className="font-medium">
                            {gateName ? `Gate: ${gateName}` : 'Approval request'}
                            {stageName ? ` (${stageName})` : ''}
                          </div>
                          <div>{gatePrompt}</div>
                          {workItemId ? (
                            <div className="text-[11px] text-muted-foreground">
                              Work Item: <code>{workItemId}</code>
                            </div>
                          ) : null}
                        </div>
                      ) : null}
                      <details className="text-xs">
                        <summary className="cursor-pointer text-muted-foreground hover:text-foreground">
                          Raw payload JSON
                        </summary>
                        <code className="mt-1 text-[11px] block break-all rounded bg-muted/40 p-1.5">
                          {formatJSON(payload)}
                        </code>
                      </details>
                      {securityWarning ? (
                        <div className="rounded border border-destructive/40 bg-destructive/10 px-2 py-1 text-[11px] text-destructive">
                          {securityWarning}
                        </div>
                      ) : null}
                      {options.length > 0 && isPending ? (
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
                    <td className="px-3 py-2 text-right">
                      {isPending ? (
                        <div className="flex flex-col items-end gap-1.5 min-w-[148px]">
                          <Input
                            aria-label={`Decision reason for ${a.id}`}
                            value={reasons[a.id] ?? ''}
                            onChange={(e) =>
                              setReasons((prev) => ({ ...prev, [a.id]: e.target.value }))
                            }
                            placeholder="Reason (optional)"
                            className="h-7 text-xs"
                          />
                          <div className="space-x-1">
                            <Button
                              size="sm"
                              variant="default"
                              disabled={decide.isPending}
                              onClick={() =>
                                decide.mutate({
                                  id: a.id,
                                  decision: 'approve',
                                  reason: reasons[a.id]?.trim() || 'admin console approve',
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
                                    reason: reasons[a.id]?.trim() || 'admin console deny',
                                    ...(chosenOptionId ? { optionId: chosenOptionId } : {}),
                                  });
                                }
                              }}
                            >
                              Deny
                            </Button>
                          </div>
                        </div>
                      ) : (
                        <div className="text-xs text-muted-foreground space-y-0.5 text-right">
                          <div className="font-medium text-foreground">{a.decision_by || '—'}</div>
                          {a.decision_reason ? <div>{a.decision_reason}</div> : null}
                          {a.decision_at ? (
                            <div className="text-[11px]">{formatTimestamp(a.decision_at)}</div>
                          ) : null}
                        </div>
                      )}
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
            reason: reasons[confirmDenyId]?.trim() || 'admin console deny',
            ...(opt ? { optionId: opt } : {}),
          });
        }}
      />
    </>
  );
}
