import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useParams } from 'react-router-dom';
import { getImprovement, listImprovements, runImprovementNow } from '~/api/improvements';
import { Badge } from '~/components/ui/badge';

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

  const proposal = detail.data?.proposal;
  const regressions = detail.data?.regressions ?? [];
  const diffPatch = detail.data?.diff_patch ?? proposal?.diff_patch ?? '';
  const approvalId = detail.data?.approval_id ?? proposal?.approval_id ?? '';

  return (
    <div className={embedded ? 'space-y-3' : undefined}>
      <div className={embedded ? 'flex items-center justify-between gap-2 flex-wrap' : 'flex items-center justify-between mb-4'}>
        {embedded ? (
          <h2 className="text-lg font-semibold">Đề xuất tự cải tiến</h2>
        ) : (
          <h1 className="text-2xl font-semibold">Self-improvement proposals</h1>
        )}
        <button
          type="button"
          className="rounded-md border border-border px-3 py-1 text-sm hover:bg-muted disabled:opacity-50"
          disabled={runNow.isPending || factoryId === ''}
          onClick={() => runNow.mutate()}
        >
          {embedded ? 'Chạy đánh giá ngay' : 'Run now'}
        </button>
      </div>
      {runNow.isError && (
        <p role="alert" className="text-xs text-destructive mb-2">
          {embedded
            ? `Không thể chạy tự cải tiến: ${runNow.error instanceof Error ? runNow.error.message : String(runNow.error)}`
            : `Run failed: ${runNow.error instanceof Error ? runNow.error.message : String(runNow.error)}`}
        </p>
      )}
      {error && (
        <p role="alert" className="text-xs text-destructive mb-2">
          {embedded ? 'Không thể tải danh sách đề xuất.' : 'Unable to load proposals.'}
        </p>
      )}
      {isLoading ? (
        <p className="text-muted-foreground">
          {embedded ? 'Đang tải đề xuất…' : 'Loading proposals…'}
        </p>
      ) : (
        <div className="rounded-lg border border-border bg-card overflow-x-auto">
          <table className="w-full text-sm border-collapse">
            <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
              <tr>
                <th className="text-left px-3 py-2.5 font-medium">{embedded ? 'Mã' : 'ID'}</th>
                <th className="text-left px-3 py-2.5 font-medium">Worker</th>
                <th className="text-left px-3 py-2.5 font-medium">{embedded ? 'Trạng thái' : 'Status'}</th>
                <th className="text-left px-3 py-2.5 font-medium">{embedded ? 'Số lỗi' : 'Failures'}</th>
                <th className="text-left px-3 py-2.5 font-medium">{embedded ? 'Phê duyệt / PR' : 'Decision / PR'}</th>
              </tr>
            </thead>
            <tbody>
              {items.map((p) => (
                <tr
                  key={p.id}
                  className={`border-t border-border/45 cursor-pointer hover:bg-accent/50 transition-colors duration-150 ${selected === p.id ? 'bg-muted/60' : ''}`}
                  onClick={() => setSelected(p.id)}
                >
                  <td className="p-2 font-mono">{p.id}</td>
                  <td className="p-2">{p.worker_slug}</td>
                  <td className="p-2"><Badge variant="secondary">{p.status}</Badge></td>
                  <td className="p-2">{p.failure_count}</td>
                  <td className="p-2">
                    {p.pr_url ? (
                      <a
                        href={p.pr_url}
                        target="_blank"
                        rel="noreferrer"
                        className="underline"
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
              {items.length === 0 && (
                <tr>
                  <td colSpan={5} className="p-4 text-center text-muted-foreground">
                    {embedded ? 'Chưa có đề xuất nào.' : 'No proposals yet.'}
                  </td>
                </tr>
              )}
            </tbody>
          </table>
        </div>
      )}
      {selected && detail.data && (
        <div className="mt-4 rounded-md border border-border p-3 text-sm space-y-2">
          <div className="flex items-center justify-between gap-2 flex-wrap">
            <h3 className="font-semibold">
              {proposal?.title ? `${selected} — ${proposal.title}` : selected}
            </h3>
            <div className="flex items-center gap-2 text-xs text-muted-foreground">
              {proposal?.status && <Badge variant="secondary">{proposal.status}</Badge>}
              {approvalId && (
                <span>
                  {embedded ? `Phê duyệt: ${approvalId}` : `Approval: ${approvalId}`}
                </span>
              )}
            </div>
          </div>
          {detail.data.decision_blocked && (
            <p role="status" className="rounded border border-border bg-muted/40 px-2 py-1 text-xs">
              {detail.data.decision_blocked === 'self_approval'
                ? 'Bạn là người chạy đề xuất này nên không tự duyệt được. Cần một quản trị viên khác của workspace.'
                : 'Bạn không nằm trong nhóm được duyệt đề xuất này. Cần một quản trị viên của workspace.'}
            </p>
          )}
          {proposal?.summary_md && (
            <p className="text-xs text-muted-foreground whitespace-pre-wrap">{proposal.summary_md}</p>
          )}
          {regressions.length > 0 && (
            <div className="space-y-1">
              <div className="text-xs font-medium">
                {embedded ? `Lỗi hồi quy (${regressions.length})` : `Regressions (${regressions.length})`}
              </div>
              <ul className="space-y-1 text-xs">
                {regressions.map((r) => (
                  <li key={r.scorer_result_id} className="rounded border border-border px-2 py-1">
                    <span className="font-mono">{r.scorer_slug}</span> · {r.classification ?? r.status} ({r.score})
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
            <pre className="whitespace-pre-wrap text-xs bg-muted/40 rounded p-2 overflow-x-auto">
              {diffPatch || (embedded ? 'Không có diff đính kèm.' : 'No diff attached.')}
            </pre>
          </div>
        </div>
      )}
    </div>
  );
}
