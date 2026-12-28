import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { listWorkspaces } from '~/api/workspaces';
import { getOrgChart, removeReportingManager, setReportingManager } from '~/api/org';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { emitToast } from '~/components/ToastHost';

/**
 * Paperclip -> AEGIS Wave Org-3: Interactive Org Chart & Reporting Hierarchy
 * (/admin/org) with acyclic chain_of_command validation.
 */
export default function OrgChart() {
  const qc = useQueryClient();
  const wsQuery = useQuery({
    queryKey: ['workspaces'],
    queryFn: listWorkspaces,
    staleTime: 30_000,
    retry: false,
  });

  const workspaces = wsQuery.data?.items ?? [];
  const [selectedWs, setSelectedWs] = useState('');
  const wsId = selectedWs || workspaces[0]?.id || 'ws_default';

  const [subordinateId, setSubordinateId] = useState('');
  const [managerId, setManagerId] = useState('');
  const [formError, setFormError] = useState<string | null>(null);

  const chartQuery = useQuery({
    queryKey: ['org-chart', wsId],
    queryFn: () => getOrgChart(wsId),
    enabled: Boolean(wsId),
    retry: false,
  });

  const setMgrMut = useMutation({
    mutationFn: () => setReportingManager(wsId, subordinateId.trim(), managerId.trim()),
    onSuccess: (res) => {
      setSubordinateId('');
      setManagerId('');
      setFormError(null);
      void qc.invalidateQueries({ queryKey: ['org-chart', wsId] });
      emitToast(`Đã cập nhật ${res.edge.subordinate_id} → báo cáo cho ${res.edge.manager_id}.`, 'success');
    },
    onError: (err) => {
      const msg = err instanceof Error ? err.message : String(err);
      setFormError(msg);
      emitToast(msg, 'error');
    },
  });

  const removeMgrMut = useMutation({
    mutationFn: (subId: string) => removeReportingManager(wsId, subId),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['org-chart', wsId] });
      emitToast('Đã gỡ quan hệ báo cáo.', 'success');
    },
    onError: (err) => emitToast(err instanceof Error ? err.message : String(err), 'error'),
  });

  const chart = chartQuery.data;
  const edges = chart?.edges ?? [];
  const roots = chart?.roots ?? [];
  const chains = chart?.chain_of_command ?? {};

  return (
    <div className="space-y-6" data-testid="org-chart-screen">
      <div className="flex flex-wrap items-center justify-between gap-3">
        <div>
          <h1 className="text-2xl font-semibold">Sơ đồ Tổ chức (Org Chart)</h1>
          <p className="text-sm text-muted-foreground">
            Cây báo cáo chặt (không vòng lặp) cho Human & Agent Workers kèm chuỗi chỉ huy (Chain of Command).
          </p>
        </div>
        <div className="flex items-center gap-2">
          <select
            aria-label="Select workspace for org chart"
            className="h-9 rounded-md border border-border bg-background px-2 text-sm font-mono"
            value={wsId}
            onChange={(e) => setSelectedWs(e.target.value)}
          >
            {workspaces.length > 0 ? (
              workspaces.map((w) => (
                <option key={w.id} value={w.id}>
                  {w.display_name} ({w.id})
                </option>
              ))
            ) : (
              <option value="ws_default">ws_default</option>
            )}
          </select>
          <Button size="sm" variant="outline" onClick={() => void chartQuery.refetch()}>
            Làm mới
          </Button>
        </div>
      </div>

      {/* Add/Update Reporting Edge */}
      <form
        className="rounded-md border border-border bg-muted/10 p-4 space-y-3"
        onSubmit={(e) => {
          e.preventDefault();
          if (!subordinateId.trim() || !managerId.trim()) {
            setFormError('Vui lòng nhập cả Cấp dưới và Quản lý trực tiếp.');
            return;
          }
          setMgrMut.mutate();
        }}
      >
        <div className="text-sm font-semibold">Gán Quản lý trực tiếp (Reports To)</div>
        <div className="grid grid-cols-1 md:grid-cols-3 gap-2 items-end">
          <div className="space-y-1">
            <Label htmlFor="org-sub" className="text-xs">
              Cấp dưới (Subordinate ID)
            </Label>
            <Input
              id="org-sub"
              placeholder="VD: agt_coder hoặc usr_bob"
              value={subordinateId}
              onChange={(e) => setSubordinateId(e.target.value)}
            />
          </div>
          <div className="space-y-1">
            <Label htmlFor="org-mgr" className="text-xs">
              Quản lý trực tiếp (Manager ID)
            </Label>
            <Input
              id="org-mgr"
              placeholder="VD: usr_ceo hoặc agt_foreman"
              value={managerId}
              onChange={(e) => setManagerId(e.target.value)}
            />
          </div>
          <Button type="submit" disabled={setMgrMut.isPending}>
            {setMgrMut.isPending ? 'Đang lưu…' : 'Lưu quan hệ báo cáo'}
          </Button>
        </div>
        {formError ? (
          <p role="alert" className="text-xs text-destructive">
            {formError}
          </p>
        ) : null}
      </form>

      {/* Roots & Tree */}
      <div className="grid grid-cols-1 lg:grid-cols-2 gap-4">
        <section className="rounded-md border border-border p-4 space-y-2">
          <h2 className="text-sm font-semibold">Lãnh đạo gốc (Roots · {roots.length})</h2>
          {roots.length === 0 ? (
            <p className="text-xs text-muted-foreground">Chưa có quan hệ báo cáo nào trong workspace này.</p>
          ) : (
            <div className="flex flex-wrap gap-2">
              {roots.map((r) => (
                <Badge key={r} variant="default" className="font-mono">
                  {r}
                </Badge>
              ))}
            </div>
          )}
        </section>

        <section className="rounded-md border border-border p-4 space-y-2">
          <h2 className="text-sm font-semibold">Danh sách Quan hệ Báo cáo ({edges.length})</h2>
          {edges.length === 0 ? (
            <p className="text-xs text-muted-foreground">Chưa có cạnh báo cáo nào.</p>
          ) : (
            <div className="space-y-1.5">
              {edges.map((e) => (
                <div
                  key={e.subordinate_id}
                  className="flex items-center justify-between gap-2 rounded border border-border px-3 py-1.5 text-xs"
                >
                  <div className="space-y-0.5">
                    <div className="font-mono">
                      <strong>{e.subordinate_id}</strong> → reports to <strong>{e.manager_id}</strong>
                    </div>
                    <div className="text-[11px] text-muted-foreground font-mono">
                      Chain: {(chains[e.subordinate_id] ?? []).join(' → ') || '—'}
                    </div>
                  </div>
                  <button
                    type="button"
                    className="text-destructive hover:underline shrink-0"
                    onClick={() => removeMgrMut.mutate(e.subordinate_id)}
                  >
                    Gỡ
                  </button>
                </div>
              ))}
            </div>
          )}
        </section>
      </div>
    </div>
  );
}
