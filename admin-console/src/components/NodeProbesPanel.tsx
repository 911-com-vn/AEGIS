import { useQuery } from '@tanstack/react-query';
import { listNodeProbes } from '~/api/paperclip_waves';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';

/**
 * Paperclip Wave 10 #19: Adapter Environment Pre-Flight Probe & Typed Failure Classification.
 */
export function NodeProbesPanel() {
  const probesQuery = useQuery({
    queryKey: ['node-probes'],
    queryFn: listNodeProbes,
    refetchInterval: 15_000,
    retry: false,
  });

  const probes = probesQuery.data?.probes ?? [];

  return (
    <section
      className="mt-6 rounded-md border border-border p-4 space-y-3"
      data-testid="node-probes-panel"
    >
      <div className="flex items-center justify-between gap-2">
        <div>
          <h2 className="text-sm font-semibold">Adapter Pre-Flight Probes (#19)</h2>
          <p className="text-xs text-muted-foreground">
            Trạng thái kiểm tra môi trường CLI / Auth trên từng Node trước khi nhận job.
          </p>
        </div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          onClick={() => void probesQuery.refetch()}
        >
          Làm mới Probe
        </Button>
      </div>

      {probes.length === 0 ? (
        <p className="text-xs text-muted-foreground">
          Chưa ghi nhận báo cáo Pre-Flight Probe nào từ các node.
        </p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-xs">
            <thead>
              <tr className="border-b border-border text-left text-muted-foreground">
                <th className="py-1.5 pr-3">Node</th>
                <th className="py-1.5 pr-3">Engine</th>
                <th className="py-1.5 pr-3">Trạng thái</th>
                <th className="py-1.5 pr-3">Phân loại lỗi</th>
                <th className="py-1.5 pr-3">Retryable</th>
                <th className="py-1.5">Chi tiết</th>
              </tr>
            </thead>
            <tbody>
              {probes.map((p) => (
                <tr key={`${p.node_id}-${p.engine}`} className="border-b border-border/60">
                  <td className="py-1.5 pr-3 font-mono">{p.node_id}</td>
                  <td className="py-1.5 pr-3 font-mono">{p.engine}</td>
                  <td className="py-1.5 pr-3">
                    <Badge variant={p.status === 'ok' ? 'success' : 'destructive'}>
                      {p.status}
                    </Badge>
                  </td>
                  <td className="py-1.5 pr-3 font-mono">{p.failure_class || '—'}</td>
                  <td className="py-1.5 pr-3">
                    <Badge variant={p.retryable ? 'warning' : 'outline'}>
                      {p.retryable ? 'retryable' : 'terminal'}
                    </Badge>
                  </td>
                  <td className="py-1.5 text-muted-foreground">{p.detail || '—'}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </section>
  );
}
