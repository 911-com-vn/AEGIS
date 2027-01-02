import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createAutomation,
  fireStandaloneAutomation,
  listAutomations,
  toggleAutomation,
} from '~/api/automations';
import { useLocale } from '~/hooks/useLocale';
import { t } from '~/i18n/messages';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { Select } from '~/components/ui/select';
import { EmptyState } from '~/components/EmptyState';
import { PaginationBar } from '~/components/PaginationBar';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { ChatConnectorsPanel } from '~/components/ChatConnectorsPanel';
import { emitToast } from '~/components/ToastHost';

export default function Automations() {
  const locale = useLocale();
  const qc = useQueryClient();

  const listQuery = useQuery({
    queryKey: ['standalone-automations'],
    queryFn: listAutomations,
    refetchInterval: 15_000,
  });

  const [prompt, setPrompt] = useState('');
  const [engine, setEngine] = useState('claude');
  const [lane, setLane] = useState('background');
  const [triggerKind, setTriggerKind] = useState<'interval' | 'db_change'>('interval');
  const [intervalSec, setIntervalSec] = useState('3600');
  const [tableSlug, setTableSlug] = useState('');
  const [dbOps, setDbOps] = useState<string[]>(['insert', 'update']);
  const [formError, setFormError] = useState<string | null>(null);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);

  const toggleDbOp = (op: string) => {
    setDbOps((prev) => (prev.includes(op) ? prev.filter((x) => x !== op) : [...prev, op]));
  };

  const createMut = useMutation({
    mutationFn: () =>
      createAutomation(
        triggerKind === 'db_change'
          ? {
              prompt: prompt.trim(),
              engine: engine.trim() || undefined,
              lane: lane.trim() || undefined,
              trigger_kind: 'db_change',
              table_slug: tableSlug.trim(),
              ops: dbOps.length > 0 ? dbOps : ['insert', 'update'],
            }
          : {
              prompt: prompt.trim(),
              engine: engine.trim() || undefined,
              lane: lane.trim() || undefined,
              trigger_kind: 'interval',
              interval_seconds: Math.max(1, Number(intervalSec) || 3600),
            },
      ),
    onSuccess: (created) => {
      setPrompt('');
      setTableSlug('');
      setFormError(null);
      void qc.invalidateQueries({ queryKey: ['standalone-automations'] });
      emitToast(`Created automation ${created.id}`, 'success');
    },
    onError: (e: unknown) => {
      setFormError(e instanceof Error ? e.message : String(e));
    },
  });

  const toggleMut = useMutation({
    mutationFn: ({ id, enabled }: { id: string; enabled: boolean }) => toggleAutomation(id, enabled),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['standalone-automations'] });
      emitToast('Automation updated', 'success');
    },
    onError: (e: unknown) => {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  const fireMut = useMutation({
    mutationFn: (id: string) => fireStandaloneAutomation(id),
    onSuccess: (res, id) => {
      void qc.invalidateQueries({ queryKey: ['standalone-automations'] });
      emitToast(`Fired ${id} (${res.fired} run)`, 'success');
    },
    onError: (e: unknown) => {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  const items = listQuery.data?.items ?? [];
  const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  const safePage = Math.min(Math.max(1, page), totalPages);
  const pagedItems = items.slice((safePage - 1) * pageSize, safePage * pageSize);

  return (
    <div className="w-full space-y-5">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div className="space-y-0.5">
          <div className="flex items-center gap-2.5 flex-wrap">
            <h1 className="font-mono text-2xl font-semibold tracking-tight">{t(locale, 'automations.title')}</h1>
            <Badge variant="outline" className="tabular-nums whitespace-nowrap">{items.length}</Badge>
          </div>
          <p className="text-sm text-muted-foreground">{t(locale, 'automations.subtitle')}</p>
        </div>
        <Button size="sm" variant="outline" onClick={() => void listQuery.refetch()}>
          {t(locale, 'automations.refresh')}
        </Button>
      </div>

      <form
        className="rounded-lg border border-border bg-card p-4 space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (!prompt.trim()) {
            setFormError('Prompt is required.');
            return;
          }
          if (triggerKind === 'db_change') {
            if (!tableSlug.trim()) {
              setFormError('Table slug is required for db_change trigger.');
              return;
            }
            if (dbOps.length === 0) {
              setFormError('Select at least one operation (insert, update, or delete).');
              return;
            }
          } else {
            const sec = Number(intervalSec);
            if (!Number.isFinite(sec) || sec <= 0) {
              setFormError('Interval seconds must be > 0.');
              return;
            }
          }
          createMut.mutate();
        }}
      >
        <h2 className="text-sm font-semibold">{t(locale, 'automations.create_title')}</h2>
        <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
          <div className="md:col-span-2">
            <Label htmlFor="auto-prompt" className="text-xs">Prompt</Label>
            <Input
              id="auto-prompt"
              value={prompt}
              onChange={(e) => setPrompt(e.target.value)}
              placeholder="Check repository health and summarize open blockers"
            />
          </div>
          <div>
            <Label htmlFor="auto-engine" className="text-xs">Engine</Label>
            <Select
              id="auto-engine"
              className="h-10 text-sm"
              value={engine}
              onChange={(e) => setEngine(e.target.value)}
            >
              <option value="claude">claude</option>
              <option value="codex">codex</option>
              <option value="agy">agy</option>
              <option value="opencode">opencode</option>
            </Select>
          </div>
          <div>
            <Label htmlFor="auto-trigger-kind" className="text-xs">Trigger</Label>
            <Select
              id="auto-trigger-kind"
              className="h-10 text-sm"
              value={triggerKind}
              onChange={(e) => setTriggerKind(e.target.value as 'interval' | 'db_change')}
            >
              <option value="interval">interval</option>
              <option value="db_change">db_change</option>
            </Select>
          </div>
        </div>
        {triggerKind === 'db_change' ? (
          <div className="grid grid-cols-1 md:grid-cols-3 gap-2 items-end">
            <div>
              <Label htmlFor="auto-table-slug" className="text-xs">Table slug</Label>
              <Input
                id="auto-table-slug"
                value={tableSlug}
                onChange={(e) => setTableSlug(e.target.value)}
                placeholder="leads"
              />
            </div>
            <div className="md:col-span-2 flex items-center gap-4 pb-2 text-xs">
              <span className="text-muted-foreground">Operations:</span>
              {(['insert', 'update', 'delete'] as const).map((op) => (
                <label key={op} className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input
                    type="checkbox"
                    checked={dbOps.includes(op)}
                    onChange={() => toggleDbOp(op)}
                  />
                  <span className="font-mono">{op}</span>
                </label>
              ))}
            </div>
          </div>
        ) : (
          <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
            <div>
              <Label htmlFor="auto-interval" className="text-xs">Interval (s)</Label>
              <Input
                id="auto-interval"
                type="number"
                min="1"
                value={intervalSec}
                onChange={(e) => setIntervalSec(e.target.value)}
              />
            </div>
          </div>
        )}
        <div className="flex items-center justify-between gap-2 flex-wrap">
          <div className="flex items-center gap-2">
            <Label htmlFor="auto-lane" className="text-xs">Lane</Label>
            <Input
              id="auto-lane"
              value={lane}
              onChange={(e) => setLane(e.target.value)}
              className="h-8 w-36 text-xs"
            />
          </div>
          <Button type="submit" size="sm" disabled={createMut.isPending}>
            {createMut.isPending ? 'Creating…' : t(locale, 'automations.create_btn')}
          </Button>
        </div>
        {formError ? (
          <p role="alert" className="text-xs text-destructive">
            {formError}
          </p>
        ) : null}
      </form>

      {listQuery.error ? (
        <QueryErrorBanner resource="automations" error={listQuery.error} />
      ) : listQuery.isLoading ? (
        <p className="text-sm text-muted-foreground">Loading automations…</p>
      ) : items.length === 0 ? (
        <EmptyState
          message={t(locale, 'automations.empty')}
          hint={t(locale, 'automations.empty_hint')}
        />
      ) : (
        <div className="rounded-lg border border-border bg-card overflow-x-auto">
          <table className="w-full text-sm border-collapse">
            <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
              <tr>
                <th scope="col" className="px-3 py-2.5 font-medium">ID</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Workspace</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Prompt</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Trigger</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Status</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">Actions</th>
              </tr>
            </thead>
            <tbody>
              {pagedItems.map((a) => (
                <tr key={a.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                  <td className="px-3 py-2 font-mono text-xs">{a.id}</td>
                  <td className="px-3 py-2 text-xs">{a.workspace_id}</td>
                  <td className="px-3 py-2 text-xs max-w-sm truncate">{a.template?.prompt}</td>
                  <td className="px-3 py-2 text-xs font-mono tabular-nums">
                    {a.trigger?.kind === 'db_change' ? (
                      <span className="inline-flex items-center gap-1.5 flex-wrap">
                        <Badge variant="outline">db_change</Badge>
                        <span>
                          {a.trigger.table_slug || '—'} [{(a.trigger.ops ?? []).join(', ') || '*'}]
                        </span>
                      </span>
                    ) : (
                      `${a.trigger?.kind} (${a.trigger?.interval_seconds ?? 0}s)`
                    )}
                  </td>
                  <td className="px-3 py-2">
                    <Badge variant={a.enabled ? 'success' : 'secondary'}>
                      {a.enabled ? 'enabled' : 'disabled'}
                    </Badge>
                  </td>
                  <td className="px-3 py-2 text-right space-x-1.5 whitespace-nowrap">
                    <Button
                      size="sm"
                      variant="outline"
                      disabled={toggleMut.isPending}
                      onClick={() => toggleMut.mutate({ id: a.id, enabled: !a.enabled })}
                    >
                      {a.enabled ? 'Disable' : 'Enable'}
                    </Button>
                    <Button
                      size="sm"
                      disabled={fireMut.isPending || a.trigger?.kind === 'db_change'}
                      title={a.trigger?.kind === 'db_change' ? 'db_change automations fire automatically on record changes' : undefined}
                      onClick={() => fireMut.mutate(a.id)}
                    >
                      Fire now
                    </Button>
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}

      {items.length > 0 ? (
        <PaginationBar
          total={items.length}
          page={safePage}
          pageSize={pageSize}
          onPageChange={setPage}
          onPageSizeChange={(nextSize) => {
            setPageSize(nextSize);
            setPage(1);
          }}
          locale={locale}
        />
      ) : null}

      <ChatConnectorsPanel />
    </div>
  );
}
