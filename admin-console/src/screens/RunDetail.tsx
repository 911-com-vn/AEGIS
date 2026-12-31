import { useCallback, useState } from 'react';
import { Link, useParams } from 'react-router-dom';
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { cancelledMessage, cancelRun, getRun, runStreamURL, steerRun } from '~/api/runs';
import { Badge } from '~/components/ui/badge';
import { Button } from '~/components/ui/button';
import { Input } from '~/components/ui/input';
import { Label } from '~/components/ui/label';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { EventStream, type SSEEvent } from '~/components/EventStream';
import { QueryErrorBanner } from '~/components/QueryErrorBanner';
import { NativeChatRecoveryBanner } from '~/components/NativeChatRecoveryBanner';
import { DelayedLoadingStatus } from '~/components/DelayedLoadingStatus';
import { FollowUpsPanel } from '~/components/FollowUpsPanel';
import { TasksPanel, type TaskStep } from '~/components/TasksPanel';
import { ReferenceChip } from '~/components/ReferenceChip';
import { AgentCommandFailure } from '~/components/AgentCommandFailure';
import { StageOutputInspector } from '~/components/StageOutputInspector';
import { emitToast } from '~/components/ToastHost';
import { formatRollingPrice } from '~/lib/ui_ux_wave_b';
import { formatDiffAnnotationsPrompt } from '~/lib/diff_annotations';
import { formatFieldError } from '~/lib/wave_f_primitives';

function formatStarted(iso?: string): string {
  if (!iso) return '—';
  const ms = Date.parse(iso);
  if (Number.isNaN(ms)) return '—';
  return new Date(ms).toLocaleString();
}

function formatDuration(ms?: number): string {
  if (typeof ms !== 'number' || !Number.isFinite(ms) || ms <= 0) return '—';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  const totalSec = Math.round(ms / 1000);
  if (totalSec < 60) return `${totalSec}s`;
  return `${Math.floor(totalSec / 60)}m ${totalSec % 60}s`;
}

interface FailedInfo {
  error?: string;
  exitCode?: number | null;
  category?: string;
}

interface PendingQuestion {
  question: string;
  options: Array<{ optionId?: string; label?: string }>;
}

const TERMINAL_RUN_STATUSES = new Set([
  'DONE',
  'COMPLETED',
  'FAILED',
  'ERROR',
  'CANCELLED',
  'ORPHANED',
]);

export function isTerminalRunStatus(status?: string | null): boolean {
  return Boolean(status && TERMINAL_RUN_STATUSES.has(status.toUpperCase()));
}

export default function RunDetail() {
  const { id = '' } = useParams();
  const qc = useQueryClient();
  const [steerText, setSteerText] = useState('');
  const [steerStatus, setSteerStatus] = useState<string | null>(null);
  const [steerError, setSteerError] = useState<string | null>(null);
  const [taskSteps, setTaskSteps] = useState<TaskStep[]>([]);
  const [failedInfo, setFailedInfo] = useState<FailedInfo | null>(null);
  const [rollingCostUsd, setRollingCostUsd] = useState<number | null>(null);
  const [injectedMcp, setInjectedMcp] = useState<string[]>([]);
  const [injectedSkills, setInjectedSkills] = useState<string[]>([]);
  const [decisionNotes, setDecisionNotes] = useState<Array<{ op: string; detail: string }>>([]);
  const [pendingQuestion, setPendingQuestion] = useState<PendingQuestion | null>(null);
  const [stageOutput, setStageOutput] = useState<{ stage: string; payload: unknown } | null>(null);
  const [diffFile, setDiffFile] = useState('');
  const [diffLine, setDiffLine] = useState('1');
  const [diffComment, setDiffComment] = useState('');
  const [showDiffReview, setShowDiffReview] = useState(false);
  const [confirmCancelOpen, setConfirmCancelOpen] = useState(false);

  const { data, isLoading, error } = useQuery({
    queryKey: ['run', id],
    queryFn: () => getRun(id),
    refetchInterval: (query) => (isTerminalRunStatus(query.state.data?.status) ? false : 5_000),
  });
  const cancelMut = useMutation({
    mutationFn: () => cancelRun(id),
    onSuccess: (res) => {
      setConfirmCancelOpen(false);
      qc.invalidateQueries({ queryKey: ['run', id] });
      qc.invalidateQueries({ queryKey: ['runs'] });
      if (res.cancelled) {
        emitToast(cancelledMessage(res), 'success');
      } else {
        emitToast(`Run ${id} is already ${res.status}`, 'default');
      }
    },
    onError: (e: unknown) => {
      setConfirmCancelOpen(false);
      emitToast(e instanceof Error ? e.message : String(e), 'error');
    },
  });
  const steer = useMutation({
    mutationFn: (text: string) => steerRun(id, text),
    onSuccess: () => {
      setSteerText('');
      setSteerError(null);
      setPendingQuestion(null);
      setSteerStatus('Steering instruction sent.');
      emitToast(`Steered run ${id}`, 'success');
    },
    onError: (e: unknown) => {
      const msg = e instanceof Error ? e.message : String(e);
      setSteerError(msg);
      setSteerStatus(null);
      emitToast(msg, 'error');
    },
  });

  const handleStreamEvent = useCallback((ev: SSEEvent) => {
    if (Array.isArray(ev.steps)) {
      setTaskSteps(ev.steps as TaskStep[]);
    }
    if (ev.type === 'failed' || ev.type === 'run.failed') {
      const exitCode =
        typeof ev.exit_code === 'number'
          ? ev.exit_code
          : typeof ev.exitCode === 'number'
            ? ev.exitCode
            : null;
      const category =
        (ev.diagnostic as { category?: string } | undefined)?.category ??
        (typeof ev.category === 'string' ? ev.category : undefined);
      const errMsg = typeof ev.error === 'string' ? ev.error : undefined;
      setFailedInfo({ error: errMsg, exitCode, category });
    }
    if (ev.type === 'run.note' && ev.kind === 'mcp') {
      if (Array.isArray(ev.mcp_servers)) {
        setInjectedMcp(ev.mcp_servers.map(String).filter(Boolean));
      }
      if (Array.isArray(ev.skills)) {
        setInjectedSkills(ev.skills.map(String).filter(Boolean));
      }
    }
    if (ev.type === 'run.note' && ev.kind === 'decision2') {
      const op = typeof ev.op === 'string' && ev.op ? ev.op : 'decision2';
      const detail = typeof ev.detail === 'string' ? ev.detail : op;
      setDecisionNotes((prev) => {
        if (prev.some((n) => n.op === op && n.detail === detail)) return prev;
        return [...prev.slice(-9), { op, detail }];
      });
    }
    if (ev.type === 'run.question.asked' && typeof ev.question === 'string') {
      const opts = Array.isArray(ev.options)
        ? (ev.options as Array<{ optionId?: string; label?: string }>)
        : [];
      setPendingQuestion({ question: ev.question, options: opts });
    }
    const usage = ev.usage as { cost_usd?: number } | undefined;
    const cost =
      typeof (ev as { cost_usd?: unknown }).cost_usd === 'number'
        ? ((ev as { cost_usd?: number }).cost_usd as number)
        : typeof usage?.cost_usd === 'number'
          ? usage.cost_usd
          : null;
    if (cost !== null && Number.isFinite(cost)) {
      setRollingCostUsd(cost);
    }
    if (
      ev.type === 'completed' ||
      ev.type === 'run.completed' ||
      ev.type === 'done' ||
      ev.result_text !== undefined ||
      ev.output !== undefined
    ) {
      const payload = ev.output ?? ev.result_text ?? ev;
      const stage = typeof ev.stage === 'string' && ev.stage ? ev.stage : `run:${id}`;
      setStageOutput({ stage, payload });
    }
  }, [id]);

  const isFailureStatus = data?.status === 'ERROR' || data?.status === 'FAILED';
  const isLiveStatus =
    data?.status === 'RUNNING' || data?.status === 'QUEUED' || data?.status === 'PENDING';
  const formattedSteerError = formatFieldError(steerError);

  return (
    <div className="space-y-4">
      <div className="flex items-start justify-between gap-3">
        <div>
          <Link to="/admin/runs" className="text-sm text-muted-foreground underline">← Runs</Link>
          <h1 className="text-2xl font-semibold mt-1">Run <code>{id}</code></h1>
        </div>
        {data && isLiveStatus ? (
          <Button
            type="button"
            size="sm"
            variant="destructive"
            disabled={cancelMut.isPending}
            onClick={() => setConfirmCancelOpen(true)}
          >
            {cancelMut.isPending ? 'Cancelling…' : 'Cancel run'}
          </Button>
        ) : null}
      </div>
      <ConfirmDialog
        open={confirmCancelOpen}
        title="Cancel active run?"
        description={`Stop run ${id} immediately via the F7 cancel channel?`}
        confirmLabel="Cancel run"
        cancelLabel="Keep running"
        destructive
        onConfirm={() => cancelMut.mutate()}
        onCancel={() => setConfirmCancelOpen(false)}
      />
      {isLoading ? <DelayedLoadingStatus loading label="Loading run…" /> : null}
      {error ? <QueryErrorBanner resource="run" error={error} /> : null}
      {data ? <NativeChatRecoveryBanner status={data.status} runId={id} /> : null}
      {data ? (
        <div className="rounded-md border border-border p-4 text-sm space-y-2">
          <div className="flex flex-wrap gap-2">
            <ReferenceChip kind="run" value={id} />
            <ReferenceChip kind="work_item" value={data.workspace_id || 'ws_default'} />
          </div>
          <div><span className="text-muted-foreground">Status:</span> {data.status}</div>
          <div><span className="text-muted-foreground">Lane:</span> {data.lane || '—'}</div>
          {data.engine ? (
            <div>
              <span className="text-muted-foreground">Engine:</span> <code>{data.engine}</code>
              {data.model ? <span className="text-muted-foreground"> · model <code>{data.model}</code></span> : null}
            </div>
          ) : null}
          {data.node_id ? (
            <div><span className="text-muted-foreground">Node:</span> <code>{data.node_id}</code></div>
          ) : null}
          <div className="tabular-nums"><span className="text-muted-foreground">Started:</span> {formatStarted(data.created_at)}</div>
          {data.duration_ms ? (
            <div className="tabular-nums"><span className="text-muted-foreground">Duration:</span> {formatDuration(data.duration_ms)}</div>
          ) : null}
          {data.started_by ? (
            <div><span className="text-muted-foreground">Started by:</span> {data.started_by}</div>
          ) : null}
          {rollingCostUsd !== null || (data.cost_usd ?? 0) > 0 ? (
            <div className="tabular-nums"><span className="text-muted-foreground">Cost:</span> {formatRollingPrice(rollingCostUsd ?? data.cost_usd ?? 0)}</div>
          ) : null}
          {injectedMcp.length > 0 || injectedSkills.length > 0 ? (
            <div className="flex flex-wrap items-center gap-1.5 pt-1">
              <span className="text-muted-foreground text-xs">Injected:</span>
              {injectedMcp.map((m) => (
                <Badge key={`mcp-${m}`} variant="secondary">mcp:{m}</Badge>
              ))}
              {injectedSkills.map((sk) => (
                <Badge key={`sk-${sk}`} variant="outline">skill:{sk}</Badge>
              ))}
            </div>
          ) : null}
          {decisionNotes.length > 0 ? (
            <div className="flex flex-wrap items-center gap-1.5 pt-1">
              <span className="text-muted-foreground text-xs">Decision 2:</span>
              {decisionNotes.map((n, idx) => (
                <Badge key={`d2-${n.op}-${idx}`} variant="outline" title={n.detail}>
                  {n.op}: {n.detail.length > 56 ? `${n.detail.slice(0, 56)}…` : n.detail}
                </Badge>
              ))}
            </div>
          ) : null}
        </div>
      ) : null}
      {data && isFailureStatus ? (
        <AgentCommandFailure
          command={`run:${id}`}
          exitCode={failedInfo?.exitCode ?? null}
          category={failedInfo?.category || 'RUN_FAILED'}
          stderrTail={
            failedInfo?.error ||
            `Run terminated with ${data.status} status. Inspect the event stream below for the last diagnostic line.`
          }
        />
      ) : null}
      {pendingQuestion ? (
        <div className="rounded-md border border-border bg-muted/30 p-3 space-y-2 text-xs">
          <div className="font-semibold">Agent question: {pendingQuestion.question}</div>
          {pendingQuestion.options.length > 0 ? (
            <div className="flex flex-wrap gap-1.5">
              {pendingQuestion.options.map((o, idx) => {
                const label = o.label || o.optionId || `Option ${idx + 1}`;
                return (
                  <Button
                    key={`${o.optionId ?? label}-${idx}`}
                    type="button"
                    size="sm"
                    variant="outline"
                    disabled={steer.isPending}
                    onClick={() => steer.mutate(label)}
                  >
                    {label}
                  </Button>
                );
              })}
            </div>
          ) : null}
        </div>
      ) : null}
      <form
        className="flex gap-2 items-center"
        onSubmit={(e) => {
          e.preventDefault();
          const t = steerText.trim();
          if (t) steer.mutate(t);
        }}
      >
        <Label htmlFor="run-steer-input" className="sr-only">
          Steer active ACP run
        </Label>
        <Input
          id="run-steer-input"
          aria-label="Steer active ACP run"
          value={steerText}
          onChange={(e) => setSteerText(e.target.value)}
          placeholder="Steer active ACP run mid-turn…"
        />
        <Button type="submit" size="sm" variant="outline" disabled={steer.isPending || !steerText.trim()}>
          {steer.isPending ? 'Sending…' : 'Steer'}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={() => setShowDiffReview((v) => !v)}>
          Diff note
        </Button>
      </form>
      {showDiffReview ? (
        <div className="rounded-md border border-border p-3 space-y-2 text-xs bg-muted/20">
          <div className="grid grid-cols-1 md:grid-cols-4 gap-2">
            <div>
              <Label htmlFor="diff-review-file" className="sr-only">
                Diff file path
              </Label>
              <Input
                id="diff-review-file"
                aria-label="Diff file path"
                value={diffFile}
                onChange={(e) => setDiffFile(e.target.value)}
                placeholder="path/to/file.go"
                className="h-8 text-xs"
              />
            </div>
            <div>
              <Label htmlFor="diff-review-line" className="sr-only">
                Diff line number
              </Label>
              <Input
                id="diff-review-line"
                aria-label="Diff line number"
                type="number"
                min="1"
                value={diffLine}
                onChange={(e) => setDiffLine(e.target.value)}
                placeholder="Line"
                className="h-8 text-xs"
              />
            </div>
            <div className="md:col-span-2">
              <Label htmlFor="diff-review-comment" className="sr-only">
                Diff review comment
              </Label>
              <Input
                id="diff-review-comment"
                aria-label="Diff review comment"
                value={diffComment}
                onChange={(e) => setDiffComment(e.target.value)}
                placeholder="Review comment…"
                className="h-8 text-xs"
              />
            </div>
          </div>
          <Button
            type="button"
            size="sm"
            variant="outline"
            onClick={() => {
              const formatted = formatDiffAnnotationsPrompt([
                { file: diffFile, line: Number(diffLine) || 1, comment: diffComment },
              ]);
              if (formatted) {
                setSteerText(formatted);
                setShowDiffReview(false);
              }
            }}
          >
            Insert diff review steer
          </Button>
        </div>
      ) : null}
      {formattedSteerError ? <p role="alert" className="text-xs text-destructive">{formattedSteerError}</p> : null}
      {steerStatus ? <p className="text-xs text-muted-foreground">{steerStatus}</p> : null}
      <FollowUpsPanel runId={id} isTerminal={isTerminalRunStatus(data?.status)} />
      <TasksPanel steps={taskSteps} />
      {stageOutput ? (
        <div>
          <h2 className="text-sm font-semibold mb-2">Stage output inspector</h2>
          <StageOutputInspector stageName={stageOutput.stage} output={stageOutput.payload} />
        </div>
      ) : null}
      <div>
        <h2 className="text-sm font-semibold mb-2">Event stream</h2>
        <EventStream url={runStreamURL(id)} onEvent={handleStreamEvent} />
      </div>
    </div>
  );
}
