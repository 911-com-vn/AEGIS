import { useState } from 'react';
import { useQuery } from '@tanstack/react-query';
import { getDecisionStats } from '~/api/system';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { formatUSD } from '~/lib/chart_format';

function formatTokens(n: number): string {
  if (n >= 1_000_000) return `${(n / 1_000_000).toFixed(2)}M`;
  if (n >= 1_000) return `${(n / 1_000).toFixed(1)}k`;
  return String(n);
}

export function evaluatorPlane(name: string): string {
  switch (name) {
    case 'node_rank_candidates':
    case 'node_triage_failure':
    case 'node_permission_triage':
    case 'node_proof_gate':
    case 'acp_model_tier':
      return 'Node / ACP';
    case 'injection_guard':
    case 'approval_triage':
    case 'policy_eval':
    case 'finding_triage':
      return 'Security';
    case 'rag_rerank':
    case 'grounding_gate':
    case 'memory_curate':
    case 'lesson_select':
      return 'Knowledge';
    case 'eval_judge':
    case 'selfimprove_prescreen':
    case 'watcher_attribution':
      return 'Eval / Watcher';
    default:
      return 'Orchestration';
  }
}

const PLANE_FILTERS = ['All', 'Node / ACP', 'Security', 'Knowledge', 'Eval / Watcher', 'Orchestration'];

export function Decision2TelemetryPanel() {
  const [plane, setPlane] = useState('All');
  const q = useQuery({
    queryKey: ['system', 'decision-stats'],
    queryFn: getDecisionStats,
    staleTime: 15_000,
    retry: false,
  });

  if (q.isLoading) {
    return (
      <section className="rounded-lg border border-border bg-card p-4 space-y-2">
        <div className="flex items-center justify-between gap-2">
          <h2 className="text-base font-semibold">Google Decision 2 Telemetry</h2>
          <Badge variant="outline">loading…</Badge>
        </div>
        <p className="text-xs text-muted-foreground">Fetching live gateway telemetry…</p>
      </section>
    );
  }

  if (q.error || !q.data) {
    return (
      <section className="rounded-lg border border-border bg-card p-4 space-y-2">
        <div className="flex items-center justify-between gap-2">
          <h2 className="text-base font-semibold">Google Decision 2 Telemetry</h2>
          <Badge variant="secondary">admin only</Badge>
        </div>
        <p className="text-xs text-muted-foreground">
          Sign in with an admin account to view live calibrated decision metrics.
        </p>
      </section>
    );
  }

  const d = q.data;
  const totalAttempts = d.succeeded + d.fallbacks;
  const fallbackPct = totalAttempts > 0 ? Math.round((d.fallbacks / totalAttempts) * 100) : 0;
  const rows = d.by_evaluator ?? [];
  const visibleRows = plane === 'All' ? rows : rows.filter((row) => evaluatorPlane(row.evaluator) === plane);

  return (
    <section
      aria-label="Google Decision 2 Telemetry"
      className="rounded-lg border border-border bg-card p-4 space-y-3"
    >
      <div className="flex items-start justify-between gap-3 flex-wrap">
        <div className="space-y-1">
          <div className="flex items-center gap-2 flex-wrap">
            <h2 className="text-base font-semibold">Google Decision 2 Telemetry</h2>
            <Badge variant={d.enabled ? 'success' : 'secondary'}>
              {d.enabled ? 'enabled' : 'disabled (deterministic fallback)'}
            </Badge>
            <Badge variant="outline">{d.model || 'gemini-decision-2'}</Badge>
            {d.sovereign_blocked > 0 ? (
              <Badge variant="outline">sovereign blocked: {d.sovereign_blocked}</Badge>
            ) : null}
          </div>
          <p className="text-xs text-muted-foreground">
            provider: {d.provider || 'gemini'} · calibrated probability scoring · $0.10 / 1M input tokens · 0 output tokens
          </p>
        </div>
        <Button
          type="button"
          size="sm"
          variant="outline"
          disabled={q.isFetching}
          onClick={() => void q.refetch()}
        >
          {q.isFetching ? 'Refreshing…' : 'Refresh'}
        </Button>
      </div>

      <div className="grid grid-cols-2 md:grid-cols-4 gap-3">
        <div className="rounded-lg border border-border bg-muted/20 px-3 py-2.5">
          <div className="text-xs text-muted-foreground">Requests</div>
          <div className="text-xl font-semibold tabular-nums">{d.requests.toLocaleString()}</div>
          <div className="text-xs text-muted-foreground tabular-nums">
            {d.succeeded.toLocaleString()} ok · {d.fallbacks.toLocaleString()} fallback
          </div>
        </div>
        <div className="rounded-lg border border-border bg-muted/20 px-3 py-2.5">
          <div className="text-xs text-muted-foreground">Fallback Rate</div>
          <div className="text-xl font-semibold tabular-nums">{fallbackPct}%</div>
          <div className="text-xs text-muted-foreground">fail-closed deterministic</div>
        </div>
        <div className="rounded-lg border border-border bg-muted/20 px-3 py-2.5">
          <div className="text-xs text-muted-foreground">Avg Latency</div>
          <div className="text-xl font-semibold tabular-nums">
            {d.succeeded > 0 ? `${Math.round(d.avg_latency_ms)} ms` : '—'}
          </div>
          <div className="text-xs text-muted-foreground">target &lt; 350 ms</div>
        </div>
        <div className="rounded-lg border border-border bg-muted/20 px-3 py-2.5">
          <div className="text-xs text-muted-foreground">Input Tokens / Cost</div>
          <div className="text-xl font-semibold tabular-nums">{formatTokens(d.input_tokens)}</div>
          <div className="text-xs text-muted-foreground tabular-nums">
            {formatUSD(d.estimated_usd)}
          </div>
        </div>
      </div>

      {rows.length > 0 ? (
        <div className="flex flex-wrap gap-2" role="group" aria-label="Filter evaluators by plane">
          {PLANE_FILTERS.map((p) => (
            <Button
              key={p}
              type="button"
              size="sm"
              variant={plane === p ? 'default' : 'outline'}
              aria-pressed={plane === p}
              onClick={() => setPlane(p)}
            >
              {`${p} (${p === 'All' ? rows.length : rows.filter((row) => evaluatorPlane(row.evaluator) === p).length})`}
            </Button>
          ))}
        </div>
      ) : null}

      {rows.length > 0 ? (
        <div className="rounded-lg border border-border bg-card overflow-x-auto">
          <table className="w-full text-xs border-collapse">
            <thead className="bg-muted/60 text-left text-xs uppercase tracking-wider text-muted-foreground">
              <tr>
                <th scope="col" className="px-3 py-2.5 font-medium">Evaluator</th>
                <th scope="col" className="px-3 py-2.5 font-medium">Plane</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">Requests</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">Succeeded</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">Fallbacks</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">Avg ms</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">Tokens</th>
                <th scope="col" className="px-3 py-2.5 font-medium text-right">Est. Cost</th>
              </tr>
            </thead>
            <tbody>
              {visibleRows.map((row) => (
                <tr key={row.evaluator} className="border-t border-border/45 hover:bg-accent/50 transition-colors duration-150">
                  <td className="px-3 py-2 font-mono text-xs">{row.evaluator}</td>
                  <td className="px-3 py-2">
                    <Badge variant={evaluatorPlane(row.evaluator) === 'Node / ACP' ? 'secondary' : 'outline'} className="whitespace-nowrap">
                      {evaluatorPlane(row.evaluator)}
                    </Badge>
                  </td>
                  <td className="px-3 py-2 text-right tabular-nums">{row.requests.toLocaleString()}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{row.succeeded.toLocaleString()}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{row.fallbacks.toLocaleString()}</td>
                  <td className="px-3 py-2 text-right tabular-nums">
                    {row.succeeded > 0 ? Math.round(row.avg_latency_ms) : '—'}
                  </td>
                  <td className="px-3 py-2 text-right tabular-nums">{formatTokens(row.input_tokens)}</td>
                  <td className="px-3 py-2 text-right tabular-nums">{formatUSD(row.estimated_usd)}</td>
                </tr>
              ))}
              {visibleRows.length === 0 ? (
                <tr className="border-t border-border/45">
                  <td colSpan={8} className="py-3 text-center text-muted-foreground">
                    No evaluators recorded for this plane yet.
                  </td>
                </tr>
              ) : null}
            </tbody>
          </table>
        </div>
      ) : (
        <p className="text-xs text-muted-foreground">
          Per-evaluator breakdown populates automatically as Gateway (Foreman, PR rubric, Security guard, RAG reranker, Eval judge, Watcher) and Universal Node / ACP (Claude, Codex, OpenCode, Antigravity/AGY) evaluators run.
        </p>
      )}
    </section>
  );
}
