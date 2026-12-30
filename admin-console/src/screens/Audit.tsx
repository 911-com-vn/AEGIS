import { useEffect, useMemo, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useMutation, useQuery } from '@tanstack/react-query';
import { searchAudit, verifyAuditChain, type AuditQuery, type AuditVerifyResult } from '~/api/audit';
import { useLocale } from '~/hooks/useLocale';
import { t } from '~/i18n/messages';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { EmptyState } from '~/components/EmptyState';
import { PaginationBar } from '~/components/PaginationBar';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { emitToast } from '~/components/ToastHost';
import type { AuditEvent } from '~/api/types';

function OutcomeBadge({ o }: { o: 'ok' | 'deny' | 'error' }) {
  if (o === 'ok') return <Badge variant="success" className="whitespace-nowrap">ok</Badge>;
  if (o === 'deny') return <Badge variant="warning" className="whitespace-nowrap">deny</Badge>;
  return <Badge variant="destructive" className="whitespace-nowrap">error</Badge>;
}

function readFiltersFromParams(sp: URLSearchParams): AuditQuery {
  return {
    q: sp.get('q') ?? '',
    actor: sp.get('actor') ?? '',
    workspace: sp.get('workspace') ?? '',
    action: sp.get('action') ?? '',
    outcome: sp.get('outcome') ?? 'all',
    since: sp.get('since') ?? '',
    until: sp.get('until') ?? '',
    limit: 500,
  };
}

function toSearchParams(q: AuditQuery): URLSearchParams {
  const sp = new URLSearchParams();
  if (q.q) sp.set('q', q.q);
  if (q.actor) sp.set('actor', q.actor);
  if (q.workspace) sp.set('workspace', q.workspace);
  if (q.action) sp.set('action', q.action);
  if (q.outcome && q.outcome !== 'all') sp.set('outcome', q.outcome);
  if (q.since) sp.set('since', q.since);
  if (q.until) sp.set('until', q.until);
  return sp;
}

function downloadFile(filename: string, content: string, mime: string) {
  const blob = new Blob([content], { type: mime });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = filename;
  a.click();
  URL.revokeObjectURL(url);
}

function csvCell(v: unknown): string {
  const s = v === undefined || v === null ? '' : String(v);
  if (s.includes('"') || s.includes(',') || s.includes('\n')) {
    return `"${s.replace(/"/g, '""')}"`;
  }
  return s;
}

export default function Audit() {
  const locale = useLocale();
  const [searchParams, setSearchParams] = useSearchParams();
  const [q, setQ] = useState<AuditQuery>(() => readFiltersFromParams(searchParams));
  const [submitted, setSubmitted] = useState<AuditQuery>(() => readFiltersFromParams(searchParams));
  const [selected, setSelected] = useState<AuditEvent | null>(null);
  const [verifyResult, setVerifyResult] = useState<AuditVerifyResult | null>(null);
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(20);

  useEffect(() => {
    const next = readFiltersFromParams(searchParams);
    setQ(next);
    setSubmitted(next);
    setPage(1);
  }, [searchParams]);

  const { data, isLoading, isFetching, error, refetch } = useQuery({
    queryKey: ['audit', submitted],
    queryFn: () => searchAudit(submitted),
  });

  const verifyMut = useMutation({
    mutationFn: () => verifyAuditChain(5000),
    onSuccess: (res) => {
      setVerifyResult(res);
      emitToast(
        res.ok
          ? `${t(locale, 'audit.verify.ok')} (${res.checked})`
          : `${t(locale, 'audit.verify.fail')} @ ${res.broken_id ?? res.broken_at}`,
        res.ok ? 'success' : 'error',
      );
    },
    onError: (e: unknown) => {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  function search() {
    const same =
      q.q === submitted.q &&
      q.actor === submitted.actor &&
      q.workspace === submitted.workspace &&
      q.action === submitted.action &&
      q.outcome === submitted.outcome &&
      q.since === submitted.since &&
      q.until === submitted.until;
    setSearchParams(toSearchParams(q), { replace: true });
    if (same) {
      void refetch();
    } else {
      setSubmitted({ ...q });
    }
  }

  function resetFilters() {
    const empty: AuditQuery = {
      q: '',
      actor: '',
      workspace: '',
      action: '',
      outcome: 'all',
      since: '',
      until: '',
      limit: 500,
    };
    setQ(empty);
    setSubmitted(empty);
    setSearchParams(new URLSearchParams(), { replace: true });
  }

  const items = data?.items ?? [];

  const summary = useMemo(() => {
    let ok = 0;
    let deny = 0;
    let err = 0;
    for (const e of items) {
      if (e.outcome === 'ok') ok += 1;
      else if (e.outcome === 'deny') deny += 1;
      else err += 1;
    }
    return { total: items.length, ok, deny, err };
  }, [items]);

  const totalPages = Math.max(1, Math.ceil(items.length / pageSize));
  const safePage = Math.min(page, totalPages);
  const pageStart = (safePage - 1) * pageSize;
  const pagedItems = items.slice(pageStart, pageStart + pageSize);

  function handleSearchKeyDown(e: React.KeyboardEvent<HTMLInputElement>) {
    if (e.key !== 'Enter') return;
    if (e.nativeEvent.isComposing || e.keyCode === 229) return;
    e.preventDefault();
    search();
  }

  function exportJson() {
    downloadFile(
      `aegis-audit-${Date.now()}.json`,
      JSON.stringify(items, null, 2),
      'application/json',
    );
  }

  function exportCsv() {
    const header = [
      'id',
      'ts',
      'principal_id',
      'workspace_id',
      'action',
      'outcome',
      'run_id',
      'task_id',
      'approval_id',
      'run_started_by',
      'authority_chain',
      'detail',
      'row_hash',
    ].join(',');
    const rows = items.map((e) =>
      [
        e.id,
        e.ts,
        e.principal_id,
        e.workspace_id,
        e.action,
        e.outcome,
        e.run_id ?? '',
        e.task_id ?? '',
        e.approval_id ?? '',
        e.run_started_by ?? '',
        (e.authority_chain ?? []).join('>'),
        e.detail ?? '',
        e.row_hash ?? '',
      ]
        .map(csvCell)
        .join(','),
    );
    downloadFile(`aegis-audit-${Date.now()}.csv`, [header, ...rows].join('\n'), 'text/csv');
  }

  return (
    <div className="w-full space-y-5">
      <div className="flex items-center justify-between gap-3 flex-wrap">
        <div className="flex items-center gap-2.5 flex-wrap">
          <h1 className="font-mono text-2xl font-semibold tracking-tight">{t(locale, 'audit.title')}</h1>
          <Badge variant="outline" className="tabular-nums whitespace-nowrap">
            {summary.total} {locale === 'vi' ? 'sự kiện' : 'events'}
          </Badge>
        </div>
        <div className="flex items-center gap-2 flex-wrap">
          <Button
            size="sm"
            variant="outline"
            disabled={verifyMut.isPending}
            onClick={() => verifyMut.mutate()}
          >
            {verifyMut.isPending ? t(locale, 'audit.action.verifying') : t(locale, 'audit.action.verify')}
          </Button>
          <Button size="sm" variant="outline" disabled={items.length === 0} onClick={exportJson}>
            {t(locale, 'audit.action.export_json')}
          </Button>
          <Button size="sm" variant="outline" disabled={items.length === 0} onClick={exportCsv}>
            {t(locale, 'audit.action.export_csv')}
          </Button>
        </div>
      </div>

      {verifyResult ? (
        <div
          role="status"
          className={`rounded-md border p-3 text-xs ${
            verifyResult.ok
              ? 'border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300'
              : 'border-destructive/40 bg-destructive/10 text-destructive'
          }`}
        >
          <strong>
            {verifyResult.ok ? t(locale, 'audit.verify.ok') : t(locale, 'audit.verify.fail')}
          </strong>{' '}
          · checked {verifyResult.checked} row(s)
          {!verifyResult.ok ? (
            <>
              {' '}
              · broken at <code>{verifyResult.broken_id ?? verifyResult.broken_at}</code>
              {verifyResult.expected_hash ? (
                <span>
                  {' '}
                  (expected <code>{verifyResult.expected_hash.slice(0, 12)}…</code>, got{' '}
                  <code>{(verifyResult.actual_hash ?? '').slice(0, 12)}…</code>)
                </span>
              ) : null}
            </>
          ) : null}
        </div>
      ) : null}

      <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
        <div className="rounded-lg border border-border bg-card px-4 py-3">
          <div className="text-xs text-muted-foreground">{locale === 'vi' ? 'Tổng sự kiện' : 'Total events'}</div>
          <div className="mt-1 font-mono text-xl font-semibold tabular-nums">{summary.total}</div>
        </div>
        <div className="rounded-lg border border-border bg-card px-4 py-3">
          <div className="text-xs text-muted-foreground">OK</div>
          <div className="mt-1 font-mono text-xl font-semibold tabular-nums text-emerald-600 dark:text-emerald-400">{summary.ok}</div>
        </div>
        <div className="rounded-lg border border-border bg-card px-4 py-3">
          <div className="text-xs text-muted-foreground">Deny</div>
          <div className="mt-1 font-mono text-xl font-semibold tabular-nums text-amber-600 dark:text-amber-400">{summary.deny}</div>
        </div>
        <div className="rounded-lg border border-border bg-card px-4 py-3">
          <div className="text-xs text-muted-foreground">Error</div>
          <div className="mt-1 font-mono text-xl font-semibold tabular-nums text-destructive">{summary.err}</div>
        </div>
      </div>

      <div className="rounded-lg border border-border bg-card p-4 grid grid-cols-1 md:grid-cols-4 gap-3 items-end">
        <div className="md:col-span-2">
          <label htmlFor="audit-q" className="block text-xs text-muted-foreground mb-1">
            {t(locale, 'audit.filter.query')}
          </label>
          <Input
            id="audit-q"
            value={q.q ?? ''}
            onChange={(e) => setQ((s) => ({ ...s, q: e.target.value }))}
            onKeyDown={handleSearchKeyDown}
            placeholder="any text, run_id, approval_id…"
          />
        </div>
        <div>
          <label htmlFor="audit-actor" className="block text-xs text-muted-foreground mb-1">
            {t(locale, 'audit.filter.actor')}
          </label>
          <Input
            id="audit-actor"
            value={q.actor ?? ''}
            onChange={(e) => setQ((s) => ({ ...s, actor: e.target.value }))}
            placeholder="usr_…"
          />
        </div>
        <div>
          <label htmlFor="audit-ws" className="block text-xs text-muted-foreground mb-1">
            {t(locale, 'audit.filter.workspace')}
          </label>
          <Input
            id="audit-ws"
            value={q.workspace ?? ''}
            onChange={(e) => setQ((s) => ({ ...s, workspace: e.target.value }))}
            placeholder="ws_…"
          />
        </div>
        <div>
          <label htmlFor="audit-action" className="block text-xs text-muted-foreground mb-1">
            {t(locale, 'audit.filter.action')}
          </label>
          <Input
            id="audit-action"
            value={q.action ?? ''}
            onChange={(e) => setQ((s) => ({ ...s, action: e.target.value }))}
            placeholder="run.dispatch"
          />
        </div>
        <div>
          <label htmlFor="audit-outcome" className="block text-xs text-muted-foreground mb-1">
            {t(locale, 'audit.filter.outcome')}
          </label>
          <select
            id="audit-outcome"
            className="flex h-10 w-full rounded-md border border-border bg-background px-2 text-sm"
            value={q.outcome ?? 'all'}
            onChange={(e) => setQ((s) => ({ ...s, outcome: e.target.value }))}
          >
            <option value="all">{t(locale, 'audit.filter.all_outcomes')}</option>
            <option value="ok">ok</option>
            <option value="deny">deny</option>
            <option value="error">error</option>
          </select>
        </div>
        <div>
          <label htmlFor="audit-since" className="block text-xs text-muted-foreground mb-1">
            {t(locale, 'audit.filter.since')}
          </label>
          <Input
            id="audit-since"
            type="datetime-local"
            value={q.since ?? ''}
            onChange={(e) => setQ((s) => ({ ...s, since: e.target.value }))}
          />
        </div>
        <div>
          <label htmlFor="audit-until" className="block text-xs text-muted-foreground mb-1">
            {t(locale, 'audit.filter.until')}
          </label>
          <Input
            id="audit-until"
            type="datetime-local"
            value={q.until ?? ''}
            onChange={(e) => setQ((s) => ({ ...s, until: e.target.value }))}
          />
        </div>
        <div className="md:col-span-4 flex items-center justify-between gap-2 pt-1 flex-wrap">
          <span className="text-xs text-muted-foreground">
            Showing {items.length} event(s) (limit {submitted.limit ?? 500})
          </span>
          <div className="flex gap-2">
            <Button type="button" variant="ghost" onClick={resetFilters}>
              {t(locale, 'audit.action.reset')}
            </Button>
            <Button onClick={search} disabled={isFetching}>
              {t(locale, 'audit.action.search')}
            </Button>
          </div>
        </div>
      </div>

      {isLoading ? <p className="text-muted-foreground">{t(locale, 'audit.loading')}</p> : null}
      {error ? <QueryErrorBanner resource="audit events" error={error} /> : null}
      {!isLoading && !error && items.length === 0 ? (
        <EmptyState message={t(locale, 'audit.empty')} />
      ) : null}

      <div className="rounded-lg border border-border bg-card overflow-x-auto">
        <table className="w-full text-sm border-collapse">
          <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
            <tr>
              <th scope="col" className="px-3 py-2.5 font-medium">When</th>
              <th scope="col" className="px-3 py-2.5 font-medium">Actor</th>
              <th scope="col" className="px-3 py-2.5 font-medium">Workspace</th>
              <th scope="col" className="px-3 py-2.5 font-medium">Action</th>
              <th scope="col" className="px-3 py-2.5 font-medium">Outcome</th>
              <th scope="col" className="px-3 py-2.5 font-medium">Refs</th>
              <th scope="col" className="px-3 py-2.5 font-medium">Detail</th>
              <th scope="col" className="px-3 py-2.5 font-medium text-right">JSON</th>
            </tr>
          </thead>
          <tbody>
            {pagedItems.map((e) => (
              <tr key={e.id} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                <td className="px-3 py-2 text-xs text-muted-foreground whitespace-nowrap tabular-nums">
                  {new Date(e.ts).toLocaleString()}
                </td>
                <td className="px-3 py-2">
                  <Link
                    className="underline text-xs hover:text-primary"
                    to={`/admin/principals?q=${encodeURIComponent(e.principal_id)}`}
                  >
                    <code>{e.principal_id}</code>
                  </Link>
                </td>
                <td className="px-3 py-2 text-xs">
                  {e.workspace_id ? (
                    <Link
                      className="underline hover:text-primary"
                      to={`/admin/workspaces?q=${encodeURIComponent(e.workspace_id)}`}
                    >
                      {e.workspace_id}
                    </Link>
                  ) : (
                    '—'
                  )}
                </td>
                <td className="px-3 py-2">
                  <code className="text-xs">{e.action}</code>
                </td>
                <td className="px-3 py-2">
                  <OutcomeBadge o={e.outcome} />
                </td>
                <td className="px-3 py-2 text-xs space-x-1.5 whitespace-nowrap">
                  {e.run_id ? (
                    <Link className="underline text-primary" to={`/admin/runs/${encodeURIComponent(e.run_id)}`}>
                      {e.run_id}
                    </Link>
                  ) : null}
                  {e.approval_id ? (
                    <Link
                      className="underline text-primary"
                      to={`/admin/approvals/${encodeURIComponent(e.approval_id)}`}
                    >
                      {e.approval_id}
                    </Link>
                  ) : null}
                  {!e.run_id && !e.approval_id ? <span className="text-muted-foreground">—</span> : null}
                </td>
                <td className="px-3 py-2 text-xs text-muted-foreground max-w-xs truncate">
                  {e.detail ?? '—'}
                </td>
                <td className="px-3 py-2 text-right">
                  <Button size="sm" variant="ghost" onClick={() => setSelected(e)}>
                    {t(locale, 'audit.action.details')}
                  </Button>
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>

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
          ariaLabel={locale === 'vi' ? 'Phân trang nhật ký kiểm toán' : 'Audit log pagination'}
        />
      ) : null}

      {selected ? (
        <aside
          aria-label={`Audit event details ${selected.id}`}
          className="fixed inset-y-0 right-0 z-40 w-full max-w-lg border-l border-border bg-background p-5 shadow-xl overflow-y-auto space-y-4"
        >
          <div className="flex items-start justify-between gap-2">
            <div>
              <h2 className="text-lg font-semibold font-mono">{selected.id}</h2>
              <p className="text-xs text-muted-foreground">
                {new Date(selected.ts).toLocaleString()}
              </p>
            </div>
            <Button size="sm" variant="ghost" onClick={() => setSelected(null)}>
              {t(locale, 'audit.action.close')}
            </Button>
          </div>
          <dl className="grid grid-cols-2 gap-2 text-xs rounded-md border border-border p-3">
            <div>
              <dt className="text-muted-foreground">Action</dt>
              <dd className="font-mono">{selected.action}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Outcome</dt>
              <dd><OutcomeBadge o={selected.outcome} /></dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Actor</dt>
              <dd className="font-mono">{selected.principal_id || '—'}</dd>
            </div>
            <div>
              <dt className="text-muted-foreground">Workspace</dt>
              <dd className="font-mono">{selected.workspace_id || '—'}</dd>
            </div>
            <div className="col-span-2">
              <dt className="text-muted-foreground">Authority chain</dt>
              <dd className="font-mono">
                {selected.authority_chain && selected.authority_chain.length > 0
                  ? selected.authority_chain.join(' → ')
                  : '—'}
              </dd>
            </div>
            {selected.run_started_by ? (
              <div className="col-span-2">
                <dt className="text-muted-foreground">Run started by</dt>
                <dd className="font-mono">
                  {selected.run_started_by}
                  {selected.run_started_by === selected.principal_id ? ' (same person decided)' : ''}
                </dd>
              </div>
            ) : null}
            <div className="col-span-2">
              <dt className="text-muted-foreground">prev_hash</dt>
              <dd className="font-mono break-all">{selected.prev_hash || '—'}</dd>
            </div>
            <div className="col-span-2">
              <dt className="text-muted-foreground">row_hash</dt>
              <dd className="font-mono break-all">{selected.row_hash || '—'}</dd>
            </div>
          </dl>
          <div className="space-y-1.5">
            <div className="flex items-center justify-between">
              <span className="text-xs font-semibold">Raw JSON</span>
              <Button
                size="sm"
                variant="outline"
                onClick={() => {
                  void navigator.clipboard?.writeText(JSON.stringify(selected, null, 2));
                  emitToast('Copied JSON', 'success');
                }}
              >
                {t(locale, 'audit.action.copy_json')}
              </Button>
            </div>
            <pre className="rounded-md border border-border bg-muted/40 p-3 text-xs overflow-x-auto">
              {JSON.stringify(selected, null, 2)}
            </pre>
          </div>
        </aside>
      ) : null}
    </div>
  );
}
