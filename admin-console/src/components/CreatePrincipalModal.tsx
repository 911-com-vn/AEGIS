import { useState } from 'react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { createPrincipal } from '~/api/principals';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { emitToast } from '~/components/ToastHost';
import { useFocusTrap } from '~/hooks/useFocusTrap';
import { FLAG_CATALOG, getFlagWarning } from '~/lib/flag_catalog';
import { t, type Locale } from '~/i18n/messages';
import type { PrincipalKind } from '~/api/types';

const RE_ID = /^(usr|agt)_[a-z0-9_]+$/;

export function CreatePrincipalModal({
  open,
  locale,
  onClose,
}: {
  open: boolean;
  locale: Locale;
  onClose: () => void;
}) {
  const qc = useQueryClient();
  const [kind, setKind] = useState<PrincipalKind>('agent');
  const [id, setId] = useState('');
  const [displayName, setDisplayName] = useState('');
  const [email, setEmail] = useState('');
  const [deptId, setDeptId] = useState('');
  const [workspacesRaw, setWorkspacesRaw] = useState('ws_default');
  const [flagsRaw, setFlagsRaw] = useState('');
  const [formErr, setFormErr] = useState('');

  const create = useMutation({
    mutationFn: () => {
      const workspaces = workspacesRaw
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      const flags = flagsRaw
        .split(',')
        .map((s) => s.trim())
        .filter(Boolean);
      return createPrincipal({
        id: id.trim(),
        kind,
        display_name: displayName.trim() || id.trim(),
        ...(email.trim() ? { email: email.trim() } : {}),
        ...(deptId.trim() ? { dept_id: deptId.trim() } : {}),
        workspaces,
        flags,
      });
    },
    onSuccess: (res) => {
      emitToast(`Created principal ${res.id}`, 'success');
      void qc.invalidateQueries({ queryKey: ['principals'] });
      setId('');
      setDisplayName('');
      setEmail('');
      setDeptId('');
      setFlagsRaw('');
      setFormErr('');
      onClose();
    },
    onError: (err: unknown) => {
      const msg = err instanceof Error ? err.message : String(err);
      setFormErr(msg);
      emitToast(msg, 'error');
    },
  });

  const trapRef = useFocusTrap<HTMLDivElement>(open, onClose);

  if (!open) return null;

  const trimmedId = id.trim();
  const prefixOk = kind === 'agent' ? trimmedId.startsWith('agt_') : trimmedId.startsWith('usr_');
  const validId = RE_ID.test(trimmedId) && prefixOk;
  const flagWarning = flagsRaw
    .split(',')
    .map((f) => getFlagWarning(f, locale))
    .find(Boolean);

  return (
    <div
      role="dialog"
      aria-modal="true"
      aria-label={t(locale, 'principals.new')}
      className="fixed inset-0 z-50 bg-black/40 flex items-center justify-center p-4"
      onClick={onClose}
    >
      <div
        ref={trapRef}
        tabIndex={-1}
        className="w-full max-w-lg rounded-xl border border-border bg-card text-card-foreground p-5 shadow-lg space-y-3 focus:outline-none"
        onClick={(e) => e.stopPropagation()}
      >
        <h2 className="text-base font-semibold">{t(locale, 'principals.new')}</h2>
        <div className="grid grid-cols-1 sm:grid-cols-2 gap-3 text-xs">
          <label className="space-y-1">
            <span className="text-muted-foreground">{t(locale, 'principals.col.kind')}</span>
            <select
              aria-label="Principal kind"
              value={kind}
              onChange={(e) => setKind(e.target.value as PrincipalKind)}
              className="h-9 w-full rounded-md border border-border bg-background px-2 text-xs"
            >
              <option value="agent">agent</option>
              <option value="human">human</option>
            </select>
          </label>
          <label className="space-y-1">
            <span className="text-muted-foreground">ID ({kind === 'agent' ? 'agt_…' : 'usr_…'})</span>
            <Input
              aria-label="Principal ID"
              value={id}
              onChange={(e) => setId(e.target.value)}
              placeholder={kind === 'agent' ? 'agt_ops_01' : 'usr_alice'}
              className="h-9 font-mono text-xs"
            />
          </label>
          <label className="space-y-1">
            <span className="text-muted-foreground">{t(locale, 'principals.col.name')}</span>
            <Input
              aria-label="Display name"
              value={displayName}
              onChange={(e) => setDisplayName(e.target.value)}
              placeholder="Ops Helper"
              className="h-9 text-xs"
            />
          </label>
          <label className="space-y-1">
            <span className="text-muted-foreground">Email</span>
            <Input
              aria-label="Email"
              value={email}
              onChange={(e) => setEmail(e.target.value)}
              placeholder="alice@company.com"
              className="h-9 text-xs"
            />
          </label>
          <label className="space-y-1">
            <span className="text-muted-foreground">Dept ID</span>
            <Input
              aria-label="Department ID"
              value={deptId}
              onChange={(e) => setDeptId(e.target.value)}
              placeholder="dpt_engineering"
              className="h-9 text-xs"
            />
          </label>
          <label className="space-y-1">
            <span className="text-muted-foreground">Workspaces (comma-separated)</span>
            <Input
              aria-label="Workspaces"
              value={workspacesRaw}
              onChange={(e) => setWorkspacesRaw(e.target.value)}
              placeholder="ws_default, ws_eng"
              className="h-9 font-mono text-xs"
            />
          </label>
        </div>

        <label className="block space-y-1 text-xs">
          <span className="text-muted-foreground">Initial flags (comma-separated)</span>
          <Input
            aria-label="Initial flags"
            list="aegis-create-flags-list"
            value={flagsRaw}
            onChange={(e) => setFlagsRaw(e.target.value)}
            placeholder="agent.profile.software_engineering"
            className="h-9 font-mono text-xs"
          />
          <datalist id="aegis-create-flags-list">
            {FLAG_CATALOG.map((f) => (
              <option key={f.flag} value={f.flag}>
                {f.label[locale]}
              </option>
            ))}
          </datalist>
        </label>

        {trimmedId && !validId ? (
          <div className="text-xs text-destructive">
            ID must match <code>{kind === 'agent' ? '^agt_[a-z0-9_]+$' : '^usr_[a-z0-9_]+$'}</code>
          </div>
        ) : null}
        {flagWarning ? <div className="text-xs text-amber-600 dark:text-amber-300">{flagWarning}</div> : null}
        {formErr ? <div className="text-xs text-destructive">{formErr}</div> : null}

        <div className="flex justify-end gap-2 pt-2">
          <Button size="sm" variant="ghost" onClick={onClose}>
            {t(locale, 'principals.action.cancel')}
          </Button>
          <Button
            size="sm"
            disabled={!validId || create.isPending}
            onClick={() => create.mutate()}
          >
            {t(locale, 'principals.action.create')}
          </Button>
        </div>
      </div>
    </div>
  );
}
