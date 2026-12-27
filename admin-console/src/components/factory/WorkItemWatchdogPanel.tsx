import { useEffect, useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  disableWorkItemWatchdog,
  getWorkItemWatchdog,
  upsertWorkItemWatchdog,
} from '~/api/collab';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { emitToast } from '~/components/ToastHost';

export function WorkItemWatchdogPanel({ workItemId }: { workItemId: string }) {
  const qc = useQueryClient();
  const [worker, setWorker] = useState('review');
  const [instructions, setInstructions] = useState('');

  const q = useQuery({
    queryKey: ['work-item-watchdog', workItemId],
    queryFn: () => getWorkItemWatchdog(workItemId),
    enabled: Boolean(workItemId),
  });

  const cfg = q.data?.watchdog ?? null;

  useEffect(() => {
    if (cfg) {
      setWorker(cfg.watchdog_worker || 'review');
      setInstructions(cfg.instructions || '');
    } else {
      setWorker('review');
      setInstructions('');
    }
  }, [cfg?.id, cfg?.watchdog_worker, cfg?.instructions, workItemId]);

  const saveMut = useMutation({
    mutationFn: () =>
      upsertWorkItemWatchdog(workItemId, {
        watchdog_worker: worker.trim(),
        instructions: instructions.trim(),
      }),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['work-item-watchdog', workItemId] });
      emitToast('Đã lưu cấu hình Task Watchdog.', 'default');
    },
    onError: (err: Error) => emitToast(`Lỗi lưu Watchdog: ${err.message}`, 'error'),
  });

  const disableMut = useMutation({
    mutationFn: () => disableWorkItemWatchdog(workItemId),
    onSuccess: () => {
      void qc.invalidateQueries({ queryKey: ['work-item-watchdog', workItemId] });
      emitToast('Đã tắt Task Watchdog.', 'default');
    },
    onError: (err: Error) => emitToast(`Lỗi tắt Watchdog: ${err.message}`, 'error'),
  });

  return (
    <div className="rounded-md border border-border p-3 space-y-2.5" data-testid="work-item-watchdog-panel">
      <div className="flex items-center justify-between gap-2 flex-wrap">
        <div className="text-xs font-semibold">Task Watchdog (Hậu kiểm tự động)</div>
        {cfg ? (
          <Badge variant={cfg.enabled ? 'default' : 'outline'}>
            {cfg.enabled ? `Đang bật (${cfg.watchdog_worker})` : 'Đã tắt'}
          </Badge>
        ) : (
          <Badge variant="outline">Chưa cấu hình</Badge>
        )}
      </div>

      {cfg?.last_reviewed_fingerprint ? (
        <div className="text-[11px] text-muted-foreground font-mono truncate">
          stop_fingerprint: {cfg.last_reviewed_fingerprint.slice(0, 16)}…
          {cfg.last_review_run_id ? ` • run: ${cfg.last_review_run_id}` : ''}
        </div>
      ) : null}

      <div className="flex flex-wrap gap-2 items-center">
        <Input
          className="max-w-[180px] h-8 text-xs"
          aria-label="Watchdog worker"
          placeholder="watchdog worker (vd: review)"
          value={worker}
          onChange={(e) => setWorker(e.target.value)}
        />
        <Button
          type="button"
          size="sm"
          disabled={!worker.trim() || saveMut.isPending}
          onClick={() => saveMut.mutate()}
        >
          {saveMut.isPending ? 'Đang lưu…' : cfg?.enabled ? 'Cập nhật Watchdog' : 'Bật Watchdog'}
        </Button>
        {cfg?.enabled ? (
          <Button
            type="button"
            size="sm"
            variant="outline"
            disabled={disableMut.isPending}
            onClick={() => disableMut.mutate()}
          >
            Tắt Watchdog
          </Button>
        ) : null}
      </div>

      <textarea
        rows={2}
        className="w-full rounded-md border border-input bg-background px-3 py-2 text-xs"
        aria-label="Watchdog instructions"
        placeholder="Hướng dẫn kiểm chứng (vd: Chỉ chấp nhận done khi có link CI xanh và không chạm db/migrations)"
        value={instructions}
        onChange={(e) => setInstructions(e.target.value)}
      />
    </div>
  );
}
