import { useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  decideApproval,
  getApproval,
  getCurrentPrincipal,
  listApprovalCards,
} from '~/api/approvals';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { SecuritySurface } from '~/components/SecuritySurface';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { ApprovalPayloadCard, extractPermissionOptions } from '~/components/ApprovalPayloadCard';
import { emitToast } from '~/components/ToastHost';
import { useLocale } from '~/hooks/useLocale';
import { t } from '~/i18n/messages';
import type { Approval } from '~/api/types';

function RiskBadge({ risk }: { risk: Approval['risk_class'] }) {
  if (risk === 'destructive') return <Badge variant="destructive">{risk}</Badge>;
  if (risk === 'write.shared' || risk === 'egress') return <Badge variant="warning">{risk}</Badge>;
  return <Badge variant="secondary">{risk}</Badge>;
}

function StateBadge({ state }: { state: Approval['state'] }) {
  if (state === 'approved') return <Badge variant="success">{state}</Badge>;
  if (state === 'denied') return <Badge variant="destructive">{state}</Badge>;
  if (state === 'expired') return <Badge variant="outline">{state}</Badge>;
  return <Badge variant="warning">{state}</Badge>;
}

function formatTimestamp(iso?: string): string {
  if (!iso || iso.startsWith('0001-01-01')) return '—';
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return '—';
  return new Date(ms).toLocaleString();
}

export default function ApprovalDetail() {
  const { id = '' } = useParams();
  const locale = useLocale();
  const qc = useQueryClient();
  const [reason, setReason] = useState('');
  const [optionId, setOptionId] = useState('');
  const [confirmApproveOpen, setConfirmApproveOpen] = useState(false);
  const [confirmDenyOpen, setConfirmDenyOpen] = useState(false);
  const [copiedKey, setCopiedKey] = useState<string | null>(null);

  const detailQuery = useQuery({
    queryKey: ['approval', id],
    queryFn: () => getApproval(id),
    enabled: Boolean(id),
  });

  const meQuery = useQuery({
    queryKey: ['me'],
    queryFn: getCurrentPrincipal,
    staleTime: 60_000,
    retry: false,
  });

  const cardsQuery = useQuery({
    queryKey: ['approval-cards', detailQuery.data?.run_id ?? ''],
    queryFn: () => listApprovalCards(detailQuery.data?.run_id),
    enabled: Boolean(detailQuery.data?.run_id),
    retry: false,
  });

  const decide = useMutation({
    mutationFn: ({
      decision,
      confirmText,
    }: {
      decision: 'approve' | 'deny';
      confirmText?: string;
    }) => {
      const a = detailQuery.data!;
      const opts = extractPermissionOptions(a.payload ?? {});
      const chosenOption = optionId || opts[0]?.optionId || '';
      return decideApproval(a.id, decision, reason.trim() || `admin console ${decision}`, {
        ...(chosenOption ? { optionId: chosenOption } : {}),
        ...(a.command_hash ? { commandHash: a.command_hash } : {}),
        ...(a.nonce ? { nonce: a.nonce } : {}),
        ...(confirmText ? { confirmText } : {}),
      });
    },
    onSuccess: (_res, vars) => {
      setConfirmApproveOpen(false);
      setConfirmDenyOpen(false);
      emitToast(`Approval ${id} ${vars.decision}d`, 'success');
      void qc.invalidateQueries({ queryKey: ['approval', id] });
      void qc.invalidateQueries({ queryKey: ['approvals'] });
      void qc.invalidateQueries({ queryKey: ['attention'] });
    },
    onError: (err: unknown) => {
      setConfirmApproveOpen(false);
      setConfirmDenyOpen(false);
      emitToast(err instanceof Error ? err.message : String(err), 'error');
    },
  });

  const copyValue = async (key: string, val: string) => {
    try {
      await navigator.clipboard.writeText(val);
      setCopiedKey(key);
      setTimeout(() => setCopiedKey((cur) => (cur === key ? null : cur)), 1500);
    } catch {
      emitToast(val, 'default');
    }
  };

  if (detailQuery.isLoading) {
    return <p className="text-muted-foreground">{t(locale, 'approvals.loading')}</p>;
  }
  if (detailQuery.error || !detailQuery.data) {
    return (
      <div className="space-y-3">
        <Link className="text-sm underline text-muted-foreground" to="/admin/approvals">
          {t(locale, 'approvals.action.back')}
        </Link>
        <QueryErrorBanner resource={`approval ${id}`} error={detailQuery.error ?? new Error('Not found')} />
      </div>
    );
  }

  const a = detailQuery.data;
  const me = meQuery.data;
  const chain = a.authority_chain?.length ? a.authority_chain : a.principal_id ? [a.principal_id] : [];
  const isSelfApproval = Boolean(me?.id && (me.id === a.principal_id || chain.includes(me.id)));
  const isAgentMe = me?.kind === 'agent';
  const blockedReason = isAgentMe
    ? t(locale, 'approvals.warn.agent_principal')
    : isSelfApproval
      ? t(locale, 'approvals.warn.self_approval')
      : null;
  const isPending = a.state === 'pending';
  const confirmPhrase = `APPROVE ${a.id}`;
  const card = (cardsQuery.data?.cards ?? []).find((c) => c.approval_id === a.id);

  return (
    <div className="space-y-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="space-y-1">
          <Link className="text-xs underline text-muted-foreground hover:text-foreground" to="/admin/approvals">
            {t(locale, 'approvals.action.back')}
          </Link>
          <h1 className="text-2xl font-semibold flex flex-wrap items-center gap-2">
            <span>{t(locale, 'approvals.detail.title')}</span>
            <code className="text-base font-mono text-muted-foreground">{a.id}</code>
          </h1>
        </div>
        <div className="flex items-center gap-1.5">
          <StateBadge state={a.state} />
          <RiskBadge risk={a.risk_class} />
          {a.action ? <Badge variant="outline">{a.action}</Badge> : null}
          {card ? (
            <Badge variant="outline">
              {t(locale, 'approvals.label.card_sync')}: {card.state} ({cardsQuery.data?.storage ?? '—'})
            </Badge>
          ) : null}
        </div>
      </div>

      <SecuritySurface title={t(locale, 'approvals.surface.title')}>
        <div className="grid grid-cols-1 md:grid-cols-2 gap-3 text-xs rounded-md border border-border bg-background p-4">
          <div>
            <span className="text-muted-foreground">{t(locale, 'approvals.col.workspace')}: </span>
            <code>{a.workspace_id || '—'}</code>
          </div>
          <div>
            <span className="text-muted-foreground">{t(locale, 'approvals.col.authority')}: </span>
            <span className="font-mono">{chain.join(' → ') || '—'}</span>
          </div>
          <div>
            <span className="text-muted-foreground">{t(locale, 'approvals.label.created')}: </span>
            {formatTimestamp(a.created_at)}
          </div>
          <div>
            <span className="text-muted-foreground">{t(locale, 'approvals.label.expires')}: </span>
            {formatTimestamp(a.expires_at)}
          </div>
          <div>
            <span className="text-muted-foreground">{t(locale, 'approvals.label.run')}: </span>
            {a.run_id ? (
              <Link className="underline" to={`/admin/runs/${encodeURIComponent(a.run_id)}`}>
                <code>{a.run_id}</code>
              </Link>
            ) : (
              '—'
            )}
          </div>
          <div>
            <span className="text-muted-foreground">{t(locale, 'approvals.label.task')}: </span>
            <code>{a.task_id || '—'}</code>
          </div>
        </div>

        <div className="mt-3 rounded-md border border-border bg-background p-4 space-y-2 text-xs">
          <div className="font-medium">{t(locale, 'approvals.detail.binding')}</div>
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-muted-foreground">{t(locale, 'approvals.label.hash')}:</span>
            <code className="break-all bg-muted/40 px-1.5 py-0.5 rounded">{a.command_hash || '—'}</code>
            {a.command_hash ? (
              <Button size="sm" variant="ghost" className="h-6 text-[11px]" onClick={() => void copyValue('hash', a.command_hash!)}>
                {copiedKey === 'hash' ? t(locale, 'approvals.action.copied') : t(locale, 'approvals.action.copy')}
              </Button>
            ) : null}
          </div>
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-muted-foreground">{t(locale, 'approvals.label.nonce')}:</span>
            <code className="break-all bg-muted/40 px-1.5 py-0.5 rounded">{a.nonce || '—'}</code>
            {a.nonce ? (
              <Button size="sm" variant="ghost" className="h-6 text-[11px]" onClick={() => void copyValue('nonce', a.nonce!)}>
                {copiedKey === 'nonce' ? t(locale, 'approvals.action.copied') : t(locale, 'approvals.action.copy')}
              </Button>
            ) : null}
          </div>
        </div>

        <div className="mt-3 rounded-md border border-border bg-background p-4">
          <ApprovalPayloadCard
            approval={a}
            locale={locale}
            selectedOptionId={optionId}
            onSelectOption={setOptionId}
            showRawByDefault
          />
        </div>

        <div className="mt-3 rounded-md border border-border bg-background p-4 space-y-2">
          <div className="text-sm font-medium">{t(locale, 'approvals.detail.decision')}</div>
          {isPending ? (
            <div className="space-y-2">
              {blockedReason ? (
                <div className="rounded border border-destructive/40 bg-destructive/10 px-3 py-2 text-xs text-destructive">
                  {blockedReason}
                </div>
              ) : null}
              <div className="flex flex-wrap items-center gap-2">
                <Input
                  aria-label="Decision reason"
                  value={reason}
                  onChange={(e) => setReason(e.target.value)}
                  placeholder={t(locale, 'approvals.label.reason')}
                  className="max-w-sm h-8 text-xs"
                />
                <Button
                  size="sm"
                  disabled={decide.isPending || Boolean(blockedReason)}
                  onClick={() => {
                    if (a.risk_class === 'destructive') {
                      setConfirmApproveOpen(true);
                    } else {
                      decide.mutate({ decision: 'approve' });
                    }
                  }}
                >
                  {t(locale, 'approvals.action.approve')}
                </Button>
                <Button
                  size="sm"
                  variant="destructive"
                  disabled={decide.isPending || Boolean(blockedReason)}
                  onClick={() => {
                    if (a.risk_class === 'destructive') {
                      setConfirmDenyOpen(true);
                    } else {
                      decide.mutate({ decision: 'deny' });
                    }
                  }}
                >
                  {t(locale, 'approvals.action.deny')}
                </Button>
              </div>
            </div>
          ) : (
            <div className="text-xs space-y-1">
              <div>
                <span className="text-muted-foreground">By: </span>
                <span className="font-medium">{a.decision_by || '—'}</span>
              </div>
              <div>
                <span className="text-muted-foreground">Reason: </span>
                {a.decision_reason || '—'}
              </div>
              <div>
                <span className="text-muted-foreground">At: </span>
                {formatTimestamp(a.decision_at)}
              </div>
              <div className="pt-1">
                <Link className="underline text-muted-foreground hover:text-foreground" to="/admin/audit">
                  {t(locale, 'approvals.detail.audit_link')}
                </Link>
              </div>
            </div>
          )}
        </div>
      </SecuritySurface>

      <ConfirmDialog
        open={confirmApproveOpen}
        title={t(locale, 'approvals.dialog.approve_destructive.title')}
        description={t(locale, 'approvals.dialog.approve_destructive.desc')}
        confirmLabel={t(locale, 'approvals.action.confirm_approve')}
        cancelLabel={t(locale, 'approvals.action.cancel')}
        destructive
        requireConfirmText={confirmPhrase}
        onCancel={() => setConfirmApproveOpen(false)}
        onConfirm={(typedText) => decide.mutate({ decision: 'approve', confirmText: typedText })}
      />
      <ConfirmDialog
        open={confirmDenyOpen}
        title={t(locale, 'approvals.dialog.deny_destructive.title')}
        description={t(locale, 'approvals.dialog.deny_destructive.desc')}
        confirmLabel={t(locale, 'approvals.action.confirm_deny')}
        cancelLabel={t(locale, 'approvals.action.cancel')}
        destructive
        onCancel={() => setConfirmDenyOpen(false)}
        onConfirm={() => decide.mutate({ decision: 'deny' })}
      />
    </div>
  );
}
