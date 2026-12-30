import { useEffect, useMemo, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useParams } from 'react-router-dom';
import { getImprovement, listImprovements, runImprovementNow } from '~/api/improvements';
import { PaginationBar } from '~/components/PaginationBar';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';

export interface FactoryImprovementsProps {
  factoryId?: string;
  embedded?: boolean;
}

export default function FactoryImprovements({
  factoryId: factoryIdProp,
  embedded = false,
}: FactoryImprovementsProps = {}) {
  const { id } = useParams<{ id: string }>();
  const factoryId = factoryIdProp ?? id ?? '';
  const qc = useQueryClient();
  const [selected, setSelected] = useState<string>('');
  const [statusFilter, setStatusFilter] = useState<string>('all');
  const [page, setPage] = useState(1);
  const [pageSize, setPageSize] = useState(10);
  const { data, isLoading, error } = useQuery({
    queryKey: ['factory-improvements', factoryId],
    queryFn: () => listImprovements(factoryId),
    enabled: factoryId !== '',
  });
  const detail = useQuery({
    queryKey: ['improvement', selected],
    queryFn: () => getImprovement(selected),
    enabled: selected !== '',
  });
  const runNow = useMutation({
    mutationFn: () => runImprovementNow(factoryId),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['factory-improvements', factoryId] });
    },
  });
  const items = data?.items ?? [];

  const statuses = useMemo(() => {
    const set = new Set<string>();
    for (const item of items) set.add(item.status);
    return Array.from(set).sort();
  }, [items]);

  const filteredItems = useMemo(() => {
    if (statusFilter === 'all') return items;
    return items.filter((p) => p.status === statusFilter);
  }, [items, statusFilter]);

  useEffect(() => {
    setPage(1);
  }, [statusFilter, pageSize, factoryId]);

  const totalPages = Math.max(1, Math.ceil(filteredItems.length / pageSize));
  const safePage = Math.min(Math.max(1, page), totalPages);
  const pagedItems = useMemo(() => {
    const start = (safePage - 1) * pageSize;
    return filteredItems.slice(start, start + pageSize);
  }, [filteredItems, safePage, pageSize]);

  const proposal = detail.data?.proposal;
  const regressions = detail.data?.regressions ?? [];
  const diffPatch = detail.data?.diff_patch ?? proposal?.diff_patch ?? '';
  const approvalId = detail.data?.approval_id ?? proposal?.approval_id ?? '';

  return (
    <div className={embedded ? 'w-full space-y-4' : 'w-full space-y-5'}>
      <div className="flex items-start justify-between gap-3 flex-wrap">
        <div className="flex flex-wrap items-center gap-2">
          {embedded ? (
            <h2 className="font-mono text-lg font-semibold tracking-tight">Đề xuất tự cải tiến</h2>
          ) : (
            <h1 className="font-mono text-2xl font-semibold tracking-tight">
              Self-improvement proposals
            </h1>
          )}
          <Badge variant="outline" className="tabular-nums whitespace-nowrap">
            {filteredItems.length} {embedded ? 'đề xuất' : 'proposals'}
          </Badge>
        </div>
        <div className="flex flex-wrap items-center gap-2">
          {statuses.length > 0 ? (
            <select
              aria-label={embedded ? 'Lọc theo trạng thái' : 'Filter by status'}
              value={statusFilter}
              onChange={(e) => setStatusFilter(e.target.value)}
              className="h-9 rounded-md border border-border bg-background px-2.5 text-xs text-foreground"
            >
              <option value="all">{embedded ? 'Tất cả trạng thái' : 'All statuses'}</option>
              {statuses.map((s) => (
                <option key={s} value={s}>
                  {s}
                </option>
              ))}
            </select>
          ) : null}
          <Button
            type="button"
            variant="outline"
            size="sm"
            className="h-9"
            disabled={runNow.isPending || factoryId === ''}
            onClick={() => runNow.mutate()}
          >
            {embedded ? 'Chạy đánh giá ngay' : 'Run now'}
          </Button>
        </div>
      </div>
      {runNow.isError && (
        <p role="alert" className="text-xs text-destructive">
          {embedded
            ? `Không thể chạy tự cải tiến: ${runNow.error instanceof Error ? runNow.error.message : String(runNow.error)}`
            : `Run failed: ${runNow.error instanceof Error ? runNow.error.message : String(runNow.error)}`}
        </p>
      )}
      {error && (
        <p role="alert" className="text-xs text-destructive">
          {embedded ? 'Không thể tải danh sách đề xuất.' : 'Unable to load proposals.'}
        </p>
      )}
      {isLoading ? (
        <p className="text-sm text-muted-foreground">
          {embedded ? 'Đang tải đề xuất…' : 'Loading proposals…'}
        </p>
      ) : (
        <div className="space-y-3">
          <div className="rounded-lg border border-border bg-card overflow-x-auto">
            <table className="w-full text-xs border-collapse">
              <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
                <tr>
                  <th scope="col" className="px-3 py-2.5 font-medium">{embedded ? 'Mã' : 'ID'}</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">Worker</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">{embedded ? 'Trạng thái' : 'Status'}</th>
                  <th scope="col" className="px-3 py-2.5 font-medium text-right">{embedded ? 'Số lỗi' : 'Failures'}</th>
                  <th scope="col" className="px-3 py-2.5 font-medium">{embedded ? 'Phê duyệt / PR' : 'Decision / PR'}</th>
                </tr>
              </thead>
              <tbody>
                {pagedItems.map((p) => (
                  <tr
                    key={p.id}
                    tabIndex={0}
                    className={`border-t border-border/45 cursor-pointer hover:bg-accent/50 transition-colors duration-150 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring focus-visible:ring-inset ${selected === p.id ? 'bg-accent/40' : ''}`}
                    onClick={() => setSelected(p.id)}
                    onKeyDown={(e) => {
                      if (e.nativeEvent.isComposing || e.keyCode === 229) return;
                      if (e.key === 'Enter' || e.key === ' ') {
                        e.preventDefault();
                        setSelected(p.id);
                      }
                    }}
                  >
                    <td className="px-3 py-2.5 font-mono whitespace-nowrap">{p.id}</td>
                    <td className="px-3 py-2.5 whitespace-nowrap">{p.worker_slug}</td>
                    <td className="px-3 py-2.5">
                      <Badge variant="secondary" className="whitespace-nowrap">{p.status}</Badge>
                    </td>
                    <td className="px-3 py-2.5 text-right font-mono tabular-nums">{p.failure_count}</td>
                    <td className="px-3 py-2.5 font-mono">
                      {p.pr_url ? (
                        <a
                          href={p.pr_url}
                          target="_blank"
                          rel="noreferrer"
                          className="text-primary underline"
                          onClick={(e) => e.stopPropagation()}
                        >
                          {p.pr_url}
                        </a>
                      ) : (
                        p.approval_id ?? '—'
                      )}
                    </td>
                  </tr>
                ))}
                {filteredItems.length === 0 && (
                  <tr>
                    <td colSpan={5} className="px-3 py-6 text-center text-muted-foreground">
                      {embedded ? 'Chưa có đề xuất nào.' : 'No proposals yet.'}
                    </td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
          {filteredItems.length > 0 ? (
            <PaginationBar
              total={filteredItems.length}
              page={safePage}
              pageSize={pageSize}
              onPageChange={setPage}
              onPageSizeChange={setPageSize}
              locale={embedded ? 'vi' : 'en'}
              ariaLabel={embedded ? 'Phân trang đề xuất cải tiến' : 'Improvement proposals pagination'}
            />
          ) : null}
        </div>
      )}
      {selected && detail.data && (
        <div className="rounded-lg border border-border bg-card p-4 text-sm space-y-3">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <h3 className="font-mono font-semibold">
              {proposal?.title ? `${selected} — ${proposal.title}` : selected}
            </h3>
            <div className="flex items-center gap-2 text-xs text-muted-foreground">
              {proposal?.status && (
                <Badge variant="secondary" className="whitespace-nowrap">{proposal.status}</Badge>
              )}
              {approvalId && (
                <span className="tabular-nums">
                  {embedded ? `Phê duyệt: ${approvalId}` : `Approval: ${approvalId}`}
                </span>
              )}
            </div>
          </div>
          {detail.data.decision_blocked && (
            <p role="status" className="rounded-md border border-border bg-muted/40 px-3 py-2 text-xs">
              {detail.data.decision_blocked === 'self_approval'
                ? 'Bạn là người chạy đề xuất này nên không tự duyệt được. Cần một quản trị viên khác của workspace.'
                : 'Bạn không nằm trong nhóm được duyệt đề xuất này. Cần một quản trị viên của workspace.'}
            </p>
          )}
          {proposal?.summary_md && (
            <p className="text-xs text-muted-foreground whitespace-pre-wrap">{proposal.summary_md}</p>
          )}
          {regressions.length > 0 && (
            <div className="space-y-1.5">
              <div className="text-xs font-medium tabular-nums">
                {embedded ? `Lỗi hồi quy (${regressions.length})` : `Regressions (${regressions.length})`}
              </div>
              <ul className="space-y-1 text-xs">
                {regressions.map((r) => (
                  <li key={r.scorer_result_id} className="rounded-md border border-border bg-background/40 px-2.5 py-1.5">
                    <span className="font-mono">{r.scorer_slug}</span> · {r.classification ?? r.status} (<span className="tabular-nums">{r.score}</span>)
                    {r.reasoning ? <span className="text-muted-foreground"> — {r.reasoning}</span> : null}
                  </li>
                ))}
              </ul>
            </div>
          )}
          <div>
            <div className="text-xs font-medium mb-1">
              {embedded ? 'Bản vá (Diff Patch)' : 'Diff patch'}
            </div>
            <pre className="whitespace-pre-wrap text-xs font-mono bg-muted/40 border border-border rounded-md p-3 overflow-x-auto">
              {diffPatch || (embedded ? 'Không có diff đính kèm.' : 'No diff attached.')}
            </pre>
          </div>
        </div>
      )}
    </div>
  );
}
