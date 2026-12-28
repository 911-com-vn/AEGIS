import { useState } from 'react';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import {
  createFactoryModelRace,
  getFactoryScoreboard,
  getWatcherPolicy,
  listFactoryModelRaces,
  listFactoryPRCards,
  listPostMergeWatches,
  triggerWatchUndo,
  updateWatcherPolicy,
  type WatcherPolicy,
} from '~/api/factoryQuality';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { emitToast } from '~/components/ToastHost';

const LADDER_LEVELS: Array<WatcherPolicy['autonomy_level']> = ['watch', 'explain', 'suggest', 'act'];

export function FactoryQualityPanel({
  workspaceId = 'ws_default',
  factoryId = 'default',
}: {
  workspaceId?: string;
  factoryId?: string;
}) {
  const qc = useQueryClient();
  const [tab, setTab] = useState<'scoreboard' | 'pr_cards' | 'model_race' | 'watcher'>('scoreboard');
  const ws = workspaceId || 'ws_default';
  const fid = factoryId || 'default';

  const scoreQ = useQuery({
    queryKey: ['fq-scoreboard', ws, fid],
    queryFn: () => getFactoryScoreboard(ws, fid),
  });
  const cardsQ = useQuery({
    queryKey: ['fq-pr-cards', ws, fid],
    queryFn: () => listFactoryPRCards(ws, fid),
    enabled: tab === 'pr_cards',
  });
  const racesQ = useQuery({
    queryKey: ['fq-races', ws, fid],
    queryFn: () => listFactoryModelRaces(ws, fid),
    enabled: tab === 'model_race',
  });
  const policyQ = useQuery({
    queryKey: ['fq-watcher-policy', ws, fid],
    queryFn: () => getWatcherPolicy(ws, fid),
    enabled: tab === 'watcher',
  });
  const watchesQ = useQuery({
    queryKey: ['fq-watches', ws, fid],
    queryFn: () => listPostMergeWatches(ws, fid),
    enabled: tab === 'watcher',
  });

  const policyMut = useMutation({
    mutationFn: (patch: Partial<WatcherPolicy>) => updateWatcherPolicy(ws, fid, patch),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['fq-watcher-policy', ws, fid] });
      emitToast({ title: 'Updated Post-Merge Watcher policy', variant: 'success' });
    },
    onError: (err: Error) => emitToast({ title: err.message, variant: 'error' }),
  });

  const undoMut = useMutation({
    mutationFn: (watchId: string) => triggerWatchUndo(ws, watchId),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['fq-watches', ws, fid] });
      emitToast({ title: 'Manual undo triggered', variant: 'success' });
    },
    onError: (err: Error) => emitToast({ title: err.message, variant: 'error' }),
  });

  const raceMut = useMutation({
    mutationFn: () =>
      createFactoryModelRace(ws, fid, {
        name: `Monthly 10-Job Race (${new Date().toISOString().slice(0, 7)})`,
        job_ids: ['job_01', 'job_02', 'job_03', 'job_04', 'job_05'],
        candidates: [
          { label: 'claude-sonnet', engine: 'claude', model: 'sonnet' },
          { label: 'codex-gpt5', engine: 'codex', model: 'gpt-5' },
        ],
      }),
    onSuccess: () => {
      qc.invalidateQueries({ queryKey: ['fq-races', ws, fid] });
      emitToast({ title: 'Queued 10-Job Private Model Race', variant: 'success' });
    },
    onError: (err: Error) => emitToast({ title: err.message, variant: 'error' }),
  });

  const sb = scoreQ.data?.scoreboard;
  const pol = policyQ.data?.policy;
  const promo = policyQ.data?.promotion;

  return (
    <section className="mt-6 rounded-lg border border-border bg-card p-4 space-y-4" data-testid="factory-quality-panel">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div>
          <h2 className="text-base font-semibold">Software Factory Quality &amp; Governance (6 Mechanisms)</h2>
          <p className="text-xs text-muted-foreground">
            Red-Before/Green-After Prove · Tamper-Proof Risk Sorter · 10s PR Cards · Loop Brakes · 5-Metric Scoreboard · 4-Step Watcher
          </p>
        </div>
        <div className="flex flex-wrap gap-1.5">
          {([
            ['scoreboard', '5-Metric Scoreboard'],
            ['pr_cards', '10s PR Cards'],
            ['model_race', '10-Job Model Race'],
            ['watcher', 'Post-Merge Watcher'],
          ] as const).map(([key, label]) => (
            <Button
              key={key}
              size="sm"
              variant={tab === key ? 'default' : 'outline'}
              onClick={() => setTab(key)}
            >
              {label}
            </Button>
          ))}
        </div>
      </div>

      {tab === 'scoreboard' && (
        <div className="space-y-3">
          {scoreQ.error && <QueryErrorBanner error={scoreQ.error} />}
          <div className="grid grid-cols-2 md:grid-cols-5 gap-3">
            <div className="rounded-md border border-border p-3">
              <div className="text-xs text-muted-foreground">Cost / Merged PR</div>
              <div className="text-lg font-semibold font-mono">${(sb?.cost_per_merged_usd ?? 0).toFixed(2)}</div>
              <div className="text-[11px] text-muted-foreground">AI ${(sb?.total_ai_usd ?? 0).toFixed(2)} + Human ${(sb?.total_human_review_usd ?? 0).toFixed(2)}</div>
            </div>
            <div className="rounded-md border border-border p-3">
              <div className="text-xs text-muted-foreground">Touches / Change</div>
              <div className="text-lg font-semibold font-mono">{(sb?.touches_per_change ?? 0).toFixed(2)}</div>
              <div className="text-[11px] text-muted-foreground">Target &le; 2.0</div>
            </div>
            <div className="rounded-md border border-border p-3">
              <div className="text-xs text-muted-foreground">Merged / Started</div>
              <div className="text-lg font-semibold font-mono">{(sb?.merged_out_of_started_pct ?? 0).toFixed(1)}%</div>
              <div className="text-[11px] text-muted-foreground">{sb?.merged_count ?? 0} / {sb?.started_count ?? 0}</div>
            </div>
            <div className="rounded-md border border-border p-3">
              <div className="text-xs text-muted-foreground">Undone Later</div>
              <div className="text-lg font-semibold font-mono">{sb?.undone_later_count ?? 0}</div>
              <div className="text-[11px] text-muted-foreground">Critical: {sb?.undone_critical_count ?? 0}</div>
            </div>
            <div className="rounded-md border border-border p-3">
              <div className="text-xs text-muted-foreground">Order &rarr; Live</div>
              <div className="text-lg font-semibold font-mono">{(sb?.days_order_to_live_p50 ?? 0).toFixed(1)}d</div>
              <div className="text-[11px] text-muted-foreground">p90: {(sb?.days_order_to_live_p90 ?? 0).toFixed(1)}d</div>
            </div>
          </div>
          {(sb?.alerts?.length ?? 0) > 0 && (
            <div className="flex flex-wrap gap-1.5">
              {sb?.alerts.map((a) => (
                <Badge key={a} variant="destructive">{a}</Badge>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'pr_cards' && (
        <div className="space-y-2">
          {cardsQ.error && <QueryErrorBanner error={cardsQ.error} />}
          {(cardsQ.data?.pr_cards ?? []).length === 0 ? (
            <p className="text-xs text-muted-foreground">No 10-Second PR Evidence Cards recorded yet for this factory.</p>
          ) : (
            (cardsQ.data?.pr_cards ?? []).map((card) => (
              <div key={card.id} className="rounded-md border border-border p-3 space-y-1.5 text-xs">
                <div className="flex flex-wrap items-center justify-between gap-2">
                  <span className="font-semibold">{card.why}</span>
                  <div className="flex gap-1.5">
                    <Badge variant={card.risk_level === 'high' ? 'destructive' : card.risk_level === 'low' ? 'secondary' : 'outline'}>
                      risk: {card.risk_level}
                    </Badge>
                    <Badge variant="outline">score: {card.review_score}/5 ({card.review_rounds}r)</Badge>
                    <Badge variant={card.proof?.red_before_ok && card.proof?.green_after_ok ? 'default' : 'destructive'}>
                      {card.proof?.red_before_ok && card.proof?.green_after_ok ? 'PROVED (Red→Green)' : 'UNPROVED'}
                    </Badge>
                  </div>
                </div>
                <div className="text-muted-foreground">
                  <strong>Undo:</strong> {card.undo_plan} · <strong>Size:</strong> {card.files_changed} files (+{card.added_lines}/-{card.deleted_lines})
                </div>
              </div>
            ))
          )}
        </div>
      )}

      {tab === 'model_race' && (
        <div className="space-y-3">
          {racesQ.error && <QueryErrorBanner error={racesQ.error} />}
          <div className="flex items-center justify-between">
            <p className="text-xs text-muted-foreground">Replay up to 10 private historical jobs on prove.sh to compare true Cost-Per-Pass.</p>
            <Button size="sm" onClick={() => raceMut.mutate()} disabled={raceMut.isPending}>
              Start Private 10-Job Race
            </Button>
          </div>
          {(racesQ.data?.races ?? []).map((r) => (
            <div key={r.id} className="rounded-md border border-border p-3 flex flex-wrap items-center justify-between gap-2 text-xs">
              <div>
                <div className="font-semibold">{r.name}</div>
                <div className="text-muted-foreground">{r.job_ids?.length ?? 0} private jobs · {(r.candidates ?? []).map((c) => c.label).join(' vs ')}</div>
              </div>
              <div className="flex gap-1.5">
                <Badge variant="outline">{r.status}</Badge>
                {r.winner_candidate && <Badge variant="default">winner: {r.winner_candidate}</Badge>}
              </div>
            </div>
          ))}
        </div>
      )}

      {tab === 'watcher' && (
        <div className="space-y-3">
          {policyQ.error && <QueryErrorBanner error={policyQ.error} />}
          {watchesQ.error && <QueryErrorBanner error={watchesQ.error} />}
          <div className="rounded-md border border-border p-3 flex flex-wrap items-center justify-between gap-3 text-xs">
            <div className="space-y-1">
              <div className="font-semibold">4-Step Post-Merge Autonomy Ladder (24h Window)</div>
              <div className="flex flex-wrap gap-1.5">
                {LADDER_LEVELS.map((lvl) => (
                  <Button
                    key={lvl}
                    size="sm"
                    variant={pol?.autonomy_level === lvl ? 'default' : 'outline'}
                    onClick={() => policyMut.mutate({ autonomy_level: lvl, kill_switch_enabled: pol?.kill_switch_enabled ?? false })}
                  >
                    {lvl}
                  </Button>
                ))}
              </div>
              {promo && (
                <div className="text-muted-foreground">
                  Next: <strong>{promo.next_level}</strong> — {promo.reason}
                </div>
              )}
            </div>
            <Button
              size="sm"
              variant={pol?.kill_switch_enabled ? 'destructive' : 'outline'}
              onClick={() =>
                policyMut.mutate({
                  autonomy_level: pol?.autonomy_level ?? 'watch',
                  kill_switch_enabled: !(pol?.kill_switch_enabled ?? false),
                })
              }
            >
              Kill Switch: {pol?.kill_switch_enabled ? 'ACTIVE (Auto-Act Blocked)' : 'OFF'}
            </Button>
          </div>
          {(watchesQ.data?.watches ?? []).length === 0 ? (
            <p className="text-xs text-muted-foreground">No active 24h post-merge watches.</p>
          ) : (
            (watchesQ.data?.watches ?? []).map((w) => (
              <div key={w.id} className="rounded-md border border-border p-3 flex flex-wrap items-center justify-between gap-2 text-xs">
                <div>
                  <div className="font-semibold">
                    {w.repo || 'repo'} #{w.pr_number} ({w.rollout_stage}) · risk: {w.risk_level}
                  </div>
                  <div className="text-muted-foreground">{w.anomaly_summary || 'All 3 graphs healthy vs baseline'}</div>
                </div>
                <div className="flex items-center gap-2">
                  <Badge variant={w.status === 'watching' ? 'secondary' : 'destructive'}>{w.status}</Badge>
                  {w.status !== 'undo_executed' && w.status !== 'closed' && (
                    <Button size="sm" variant="destructive" onClick={() => undoMut.mutate(w.id)}>
                      Undo Now
                    </Button>
                  )}
                </div>
              </div>
            ))
          )}
        </div>
      )}
    </section>
  );
}
