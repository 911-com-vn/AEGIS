import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { drainBurstMachines, getBurstStatus, type BurstStatus } from '~/api/burst';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { emitToast } from '~/components/ToastHost';

export function BurstStatusCard() {
  const qc = useQueryClient();
  const { data, isLoading } = useQuery<BurstStatus>({
    queryKey: ['system', 'burst'],
    queryFn: getBurstStatus,
    refetchInterval: 15_000,
    retry: false,
  });

  const drainMut = useMutation({
    mutationFn: drainBurstMachines,
    onSuccess: (res) => {
      void qc.invalidateQueries({ queryKey: ['system', 'burst'] });
      void qc.invalidateQueries({ queryKey: ['nodes'] });
      emitToast(`Drained ${res.destroyed} cloud burst machine(s)`, 'success');
    },
    onError: (e: unknown) => {
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });

  if (isLoading || !data) return null;

  return (
    <section
      className="mt-6 rounded-lg border border-border bg-card p-4 text-card-foreground"
      data-testid="burst-status-card"
    >
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex items-center gap-2">
          <h2 className="text-sm font-semibold">Cloud Burst Provisioner</h2>
          <Badge variant={data.enabled ? 'success' : 'secondary'}>
            {data.enabled ? `${data.provider.toUpperCase()} (${data.region || 'default'})` : 'Disabled'}
          </Badge>
        </div>
        {data.enabled && data.active_count > 0 && (
          <Button
            size="sm"
            variant="destructive"
            disabled={drainMut.isPending}
            onClick={() => drainMut.mutate()}
          >
            {drainMut.isPending ? 'Draining…' : `Drain all (${data.active_count})`}
          </Button>
        )}
      </div>

      {!data.enabled ? (
        <p className="mt-2 text-xs text-muted-foreground">
          Local-first mode active. Set <code className="rounded bg-muted px-1 py-0.5">AEGIS_BURST_PROVIDER=fly</code> or{' '}
          <code className="rounded bg-muted px-1 py-0.5">daytona</code> on Gateway to burst overflow tasks to cloud microVMs.
        </p>
      ) : (
        <div className="mt-3 space-y-2 text-xs">
          <div className="flex flex-wrap gap-4 tabular-nums text-muted-foreground">
            <span>
              Active: <strong className="text-foreground">{data.active_count} / {data.max_machines}</strong>
            </span>
            <span>
              Queue trigger: <strong className="text-foreground">&ge;{data.queue_threshold}</strong>
            </span>
            <span>
              Spawned: <strong className="text-foreground">{data.spawned_total}</strong>
            </span>
            <span>
              Reaped: <strong className="text-foreground">{data.reaped_total}</strong>
            </span>
          </div>
          {data.last_error && (
            <p className="text-destructive">Last error: {data.last_error}</p>
          )}
          {data.instances.length > 0 && (
            <ul className="divide-y divide-border rounded border border-border">
              {data.instances.map((inst) => (
                <li key={inst.id} className="flex flex-wrap items-center justify-between gap-2 px-3 py-1.5">
                  <span className="font-mono">{inst.node_id || inst.name || inst.id}</span>
                  <span className="text-muted-foreground">
                    {inst.provider}/{inst.region} · {inst.state}
                  </span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </section>
  );
}
