import { useEffect, useRef, useState } from 'react';
import { EventDedup } from '~/lib/event-dedup';
import { createStatusTransactionQueue } from '~/lib/status_transaction';
import { isGroupedWithPrevious, paneSurfacePolarity } from '~/lib/ui_ux_wave_b';
import { extractLinkAndFileRefs } from '~/lib/wave_f_primitives';
import { isSafeVisualCardHTML, sanitizeVisualCardHTML } from '~/lib/visual_card';
import { groupEventsByDay } from '~/lib/wave_o_ui';
import { detectTextDirection } from '~/lib/wave_g_ui';
import { parseChatChartSpec } from '~/components/charts/WaveGCharts';
import { buildDisplayBlocks, type BlockTone, type DisplayBlock } from '~/lib/stream_formatter';

export interface SSEEvent {
  seq?: number;
  type: string;
  ts?: string;
  occurred_at?: string;
  data?: unknown;
  line?: string;
  text?: string;
  delta?: string;
  detail?: string;
  status?: string;
  error?: string;
  engine?: string;
  tool?: string;
  input?: string;
  exit_code?: number;
  attempts?: number;
  messages?: Array<{ role?: string; content?: unknown }>;
  [key: string]: unknown;
}

interface EventStreamProps {
  url: string;
  onEvent?: (e: SSEEvent) => void;
}

const MAX = 500;

const EVENT_TYPES = [
  'message',
  'auth_probe',
  'stdout',
  'stderr',
  'started',
  'completed',
  'failed',
  'cancelled',
  'orphaned',
  'retry',
  'retryUpdate',
  'recovery',
  'run.started',
  'run.output.delta',
  'run.tool.invoked',
  'run.approval.requested',
  'run.approval.decided',
  'run.question.asked',
  'run.note',
  'run.output.collapsed',
  'run.completed',
  'run.failed',
  'run.cancelled',
];

const TONE_CARD: Record<BlockTone, string> = {
  violet: 'border-l-violet-400 bg-violet-500/10 border-violet-500/25',
  sky: 'border-l-sky-400 bg-sky-500/10 border-sky-500/25',
  emerald: 'border-l-emerald-400 bg-emerald-500/10 border-emerald-500/25',
  amber: 'border-l-amber-400 bg-amber-500/10 border-amber-500/25',
  red: 'border-l-red-400 bg-red-500/10 border-red-500/25',
  indigo: 'border-l-indigo-400 bg-indigo-500/10 border-indigo-500/25',
  slate: 'border-l-slate-400 bg-card/70 border-border/60',
};

const TONE_BADGE: Record<BlockTone, string> = {
  violet: 'bg-violet-500/20 text-violet-300 border-violet-500/40',
  sky: 'bg-sky-500/20 text-sky-300 border-sky-500/40',
  emerald: 'bg-emerald-500/20 text-emerald-300 border-emerald-500/40',
  amber: 'bg-amber-500/20 text-amber-300 border-amber-500/40',
  red: 'bg-red-500/20 text-red-300 border-red-500/40',
  indigo: 'bg-indigo-500/20 text-indigo-300 border-indigo-500/40',
  slate: 'bg-muted text-muted-foreground border-border',
};

function formatTime(raw?: string): string {
  if (!raw) return '—';
  const ms = Date.parse(raw);
  if (Number.isNaN(ms)) return '—';
  return new Date(ms).toLocaleTimeString();
}

function formatNum(n?: number): string {
  if (n === undefined) return '0';
  if (n >= 1000) return `${(n / 1000).toFixed(1)}k`;
  return String(n);
}

function renderEventBody(e: SSEEvent): string {
  if (e.tool) {
    return e.input ? `${e.tool} ${e.input}` : e.tool;
  }
  if (typeof e.line === 'string' && e.line.length > 0) return e.line;
  if (typeof e.text === 'string' && e.text.length > 0) return e.text;
  if (typeof e.delta === 'string' && e.delta.length > 0) return e.delta;
  if (Array.isArray(e.messages) && e.messages.length > 0) {
    return e.messages
      .map((m) => {
        const role = m?.role ? `${m.role}: ` : '';
        const content = typeof m?.content === 'string' ? m.content : JSON.stringify(m?.content ?? '');
        return role + content;
      })
      .join('\n');
  }
  if (e.type === 'retryUpdate') {
    const tag = typeof e.tag === 'string' ? e.tag : 'provider.retry';
    const att = e.attempt !== undefined ? `attempt ${e.attempt}/${e.max_attempts ?? '?'}` : '';
    const dly = e.delay_ms !== undefined ? `wait ${e.delay_ms}ms` : '';
    const errTxt = e.error ? ` — ${e.error}` : '';
    return `[${tag}] ${[att, dly].filter(Boolean).join(', ')}${errTxt}`;
  }
  if (e.error) {
    const diag = e.diagnostic as { category?: string; retryable?: boolean } | undefined;
    const tag = diag?.category ? `[${diag.category}${diag.retryable ? ', retryable' : ''}] ` : '';
    return `${tag}error: ${e.error}`;
  }
  if (typeof e.question === 'string' && e.question.length > 0) {
    const opts = Array.isArray(e.options)
      ? (e.options as Array<{ label?: string }>).map((o) => o?.label).filter(Boolean).join(' | ')
      : '';
    return opts ? `question: ${e.question} [${opts}]` : `question: ${e.question}`;
  }
  if (e.detail) return e.status ? `${e.status} — ${e.detail}` : e.detail;
  if (e.data !== undefined) {
    return typeof e.data === 'string' ? e.data : JSON.stringify(e.data);
  }
  const summary: Record<string, unknown> = {};
  for (const k of ['engine', 'status', 'exit_code', 'attempts', 'direction', 'turn_id']) {
    if (e[k] !== undefined) summary[k] = e[k];
  }
  return Object.keys(summary).length > 0 ? JSON.stringify(summary) : JSON.stringify(e);
}

export function EventStream({ url, onEvent }: EventStreamProps) {
  const [, setTick] = useState(0);
  const [viewMode, setViewMode] = useState<'pretty' | 'raw'>('pretty');
  const eventsRef = useRef<SSEEvent[]>([]);
  const dedupRef = useRef(new EventDedup());
  const onEventRef = useRef(onEvent);
  onEventRef.current = onEvent;

  useEffect(() => {
    eventsRef.current = [];
    dedupRef.current = new EventDedup();
    setTick((n) => n + 1);

    const txQueue = createStatusTransactionQueue<SSEEvent>((batch) => {
      if (batch.length === 0) return;
      eventsRef.current.push(...batch);
      if (eventsRef.current.length > MAX) eventsRef.current = eventsRef.current.slice(-MAX);
      setTick((n) => n + 1);
      for (const item of batch) {
        onEventRef.current?.(item);
      }
    }, 16);

    const es = new EventSource(url);
    const onEvt = (ev: MessageEvent) => {
      try {
        const parsed = JSON.parse(ev.data) as SSEEvent;
        const normalized: SSEEvent = {
          ...parsed,
          type: parsed.type || ev.type || 'message',
          ts: parsed.ts || parsed.occurred_at || '',
        };
        if (!dedupRef.current.accept({
          seq: normalized.seq,
          type: normalized.type,
          ts: normalized.ts || '',
          data: normalized.data ?? normalized.line ?? normalized.messages ?? normalized.status,
        })) {
          return;
        }
        txQueue.push(normalized);
        if (eventsRef.current.length < 20) {
          txQueue.flush();
        }
      } catch {
        // ignore non-JSON keepalives
      }
    };
    EVENT_TYPES.forEach((t) => es.addEventListener(t, onEvt as EventListener));
    es.onerror = () => {};
    return () => {
      txQueue.flush();
      es.close();
    };
  }, [url]);

  const events = eventsRef.current;
  const { blocks, totalThinkingTokens } = buildDisplayBlocks(events, renderEventBody);
  const dayBuckets = groupEventsByDay(events);
  const multiDay = Object.keys(dayBuckets).length > 1;
  const polarity = paneSurfacePolarity(248, 250, 252);

  const renderPrettyBlock = (b: DisplayBlock) => {
    if (b.kind === 'thinking') {
      return (
        <div
          key={b.key}
          data-block="thinking"
          className={`flex items-center justify-between gap-2 rounded-md border border-l-[3px] px-3 py-1.5 ${TONE_CARD.violet}`}
        >
          <div className="flex items-center gap-2 min-w-0">
            <span className={`text-[10px] font-semibold uppercase px-1.5 py-0.5 rounded border ${TONE_BADGE.violet}`}>
              Thinking
            </span>
            <span className="font-semibold text-violet-200 tabular-nums">
              {b.tokens.toLocaleString()} tokens
            </span>
            <span className="text-[11px] text-violet-300/70 tabular-nums">
              (+{b.lastDelta} · {b.ticks} updates)
            </span>
          </div>
          <span className="text-[11px] text-muted-foreground tabular-nums shrink-0">
            {formatTime(b.lastTs)}
          </span>
        </div>
      );
    }

    if (b.kind === 'notice') {
      return (
        <div
          key={b.key}
          data-block="notice"
          className={`flex items-center justify-between gap-2 rounded-md border border-l-[3px] px-3 py-1 ${TONE_CARD.amber}`}
        >
          <div className="flex items-center gap-2 min-w-0">
            <span className={`text-[10px] font-semibold uppercase px-1.5 py-0.5 rounded border ${TONE_BADGE.amber}`}>
              {b.label}
            </span>
            <span className="text-amber-100/90 truncate">{b.detail}</span>
          </div>
          <span className="text-[11px] text-muted-foreground tabular-nums shrink-0">{formatTime(b.ts)}</span>
        </div>
      );
    }

    if (b.kind === 'tool_use') {
      return (
        <details
          key={b.key}
          data-block="tool_use"
          className={`rounded-md border border-l-[3px] px-3 py-2 ${TONE_CARD.sky}`}
        >
          <summary className="cursor-pointer flex items-center justify-between gap-2 list-none">
            <div className="flex items-center gap-2 min-w-0">
              <span className={`text-[10px] font-semibold uppercase px-1.5 py-0.5 rounded border ${TONE_BADGE.sky}`}>
                Tool · {b.toolName}
              </span>
              <span className="text-sky-100 truncate">{b.summary || 'View arguments'}</span>
            </div>
            <span className="text-[11px] text-muted-foreground tabular-nums shrink-0">{formatTime(b.ts)}</span>
          </summary>
          <pre className="mt-2 rounded bg-background/60 p-2 text-[11px] text-muted-foreground overflow-x-auto whitespace-pre-wrap break-words">
            {b.inputJson}
          </pre>
        </details>
      );
    }

    if (b.kind === 'tool_result') {
      const tone: BlockTone = b.isError ? 'red' : 'slate';
      return (
        <details
          key={b.key}
          data-block="tool_result"
          className={`rounded-md border border-l-[3px] px-3 py-1.5 ${TONE_CARD[tone]}`}
        >
          <summary className="cursor-pointer flex items-center justify-between gap-2 list-none">
            <div className="flex items-center gap-2 min-w-0">
              <span className={`text-[10px] font-semibold uppercase px-1.5 py-0.5 rounded border ${TONE_BADGE[tone]}`}>
                {b.isError ? 'Tool Error' : 'Tool Output'}
              </span>
              <span className="text-muted-foreground truncate">
                {b.preview.split('\n')[0] || '(empty output)'}
              </span>
              {b.lineCount > 1 ? (
                <span className="text-[10px] text-muted-foreground shrink-0">({b.lineCount} lines)</span>
              ) : null}
            </div>
            <span className="text-[11px] text-muted-foreground tabular-nums shrink-0">{formatTime(b.ts)}</span>
          </summary>
          <pre className="mt-2 rounded bg-background/60 p-2 text-[11px] text-muted-foreground max-h-60 overflow-auto whitespace-pre-wrap break-words">
            {b.fullText || '(empty)'}
          </pre>
        </details>
      );
    }

    if (b.kind === 'assistant') {
      return (
        <div
          key={b.key}
          data-block="assistant"
          className={`rounded-md border border-l-[3px] px-3 py-2 space-y-1 ${TONE_CARD.emerald}`}
        >
          <div className="flex items-center justify-between gap-2">
            <span className={`text-[10px] font-semibold uppercase px-1.5 py-0.5 rounded border ${TONE_BADGE.emerald}`}>
              Assistant
            </span>
            <span className="text-[11px] text-muted-foreground tabular-nums">{formatTime(b.ts)}</span>
          </div>
          <pre
            dir={detectTextDirection(b.text)}
            className="font-sans text-xs leading-relaxed text-foreground whitespace-pre-wrap break-words"
          >
            {b.text}
          </pre>
        </div>
      );
    }

    if (b.kind === 'result') {
      const tone: BlockTone = b.isError ? 'red' : 'emerald';
      return (
        <div
          key={b.key}
          data-block="result"
          className={`rounded-md border border-l-[3px] px-3 py-2.5 space-y-2 ${TONE_CARD[tone]}`}
        >
          <div className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className={`text-[10px] font-semibold uppercase px-1.5 py-0.5 rounded border ${TONE_BADGE[tone]}`}>
                {b.isError ? 'Run Error' : 'Run Summary'}
              </span>
              {b.turns !== undefined ? (
                <span className="text-[10px] px-1.5 py-0.5 rounded bg-background/60 border border-border tabular-nums">
                  {b.turns} turns
                </span>
              ) : null}
              {b.durationMs !== undefined ? (
                <span className="text-[10px] px-1.5 py-0.5 rounded bg-background/60 border border-border tabular-nums">
                  {(b.durationMs / 1000).toFixed(1)}s
                </span>
              ) : null}
              {b.costUsd !== undefined ? (
                <span className="text-[10px] px-1.5 py-0.5 rounded bg-background/60 border border-border tabular-nums">
                  ${b.costUsd.toFixed(3)}
                </span>
              ) : null}
              {b.cacheReadTokens ? (
                <span className="text-[10px] px-1.5 py-0.5 rounded bg-background/60 border border-border tabular-nums text-emerald-300">
                  cache {formatNum(b.cacheReadTokens)}
                </span>
              ) : null}
            </div>
            <span className="text-[11px] text-muted-foreground tabular-nums">{formatTime(b.ts)}</span>
          </div>
          {b.text ? (
            <pre
              dir={detectTextDirection(b.text)}
              className="font-sans text-xs leading-relaxed text-foreground whitespace-pre-wrap break-words"
            >
              {b.text}
            </pre>
          ) : null}
        </div>
      );
    }

    // Standard AEGIS event card
    const e = b.rawEvent as SSEEvent;
    const prevEv = b.flatIdx > 0 ? events[b.flatIdx - 1] : undefined;
    const groupedTurn = isGroupedWithPrevious(
      prevEv as { sender?: string; turn_id?: string } | undefined,
      e as { sender?: string; turn_id?: string },
    );
    const curDay = e.ts ? e.ts.slice(0, 10) : '';
    const prevDay = prevEv?.ts ? prevEv.ts.slice(0, 10) : '';
    const showDayHeader = multiDay && curDay && curDay !== prevDay && curDay !== 'unknown';
    const refs = extractLinkAndFileRefs(b.body);
    const chartSpec = parseChatChartSpec((e as { chart?: unknown }).chart);
    const cardHtml =
      typeof (e as { visual_card_html?: unknown }).visual_card_html === 'string'
        ? ((e as { visual_card_html?: string }).visual_card_html ?? '')
        : '';

    return (
      <div
        key={b.key}
        className={`rounded-md border border-l-[3px] px-3 py-2 space-y-1 ${TONE_CARD[b.tone]}`}
      >
        {showDayHeader ? (
          <div className="text-[10px] uppercase tracking-wider text-muted-foreground pb-1">{curDay}</div>
        ) : null}
        {!groupedTurn ? (
          <div className="flex items-center justify-between gap-2">
            <span className={`text-[10px] font-semibold px-1.5 py-0.5 rounded border ${TONE_BADGE[b.tone]}`}>
              {b.badge}
            </span>
            <span className="text-[11px] text-muted-foreground tabular-nums">{formatTime(b.ts)}</span>
          </div>
        ) : null}
        <pre
          dir={detectTextDirection(b.body)}
          className="whitespace-pre-wrap break-words text-foreground/90 text-xs"
        >
          {b.body}
        </pre>
        {cardHtml ? (
          isSafeVisualCardHTML(cardHtml) ? (
            <div
              data-slot="visual-card"
              className="mt-1 rounded border border-border bg-background p-2 text-foreground"
              dangerouslySetInnerHTML={{ __html: sanitizeVisualCardHTML(cardHtml) }}
            />
          ) : (
            <span className="text-xs text-destructive">Blocked unsafe visual card HTML</span>
          )
        ) : null}
        {chartSpec ? (
          <div data-slot="chat-chart" className="mt-1 rounded border border-border bg-background p-2">
            {chartSpec.title ? <div className="text-xs font-semibold mb-1">{chartSpec.title}</div> : null}
            <div className="space-y-1">
              {chartSpec.labels.map((lbl, idx) => {
                const maxVal = Math.max(...chartSpec.values, 1);
                const pct = Math.max(2, Math.round((chartSpec.values[idx] / maxVal) * 100));
                return (
                  <div key={`${lbl}-${idx}`} className="flex items-center gap-2 text-xs">
                    <span className="w-20 truncate">{lbl}</span>
                    <div className="flex-1 h-2 bg-muted rounded overflow-hidden">
                      <div className="h-full bg-primary" style={{ width: `${pct}%` }} />
                    </div>
                    <span>{chartSpec.values[idx]}</span>
                  </div>
                );
              })}
            </div>
          </div>
        ) : null}
        {refs.length > 0 ? (
          <div className="mt-1 flex flex-wrap gap-1">
            {refs.slice(0, 4).map((r, rIdx) => (
              <span
                key={`${r.kind}-${rIdx}`}
                className="rounded border border-border bg-background px-1.5 py-0.5 text-[11px] text-muted-foreground whitespace-nowrap"
              >
                {r.kind}: {r.value}
              </span>
            ))}
          </div>
        ) : null}
      </div>
    );
  };

  return (
    <div data-polarity={polarity} className="rounded-lg border border-border bg-muted/20 overflow-hidden">
      <div className="flex items-center justify-between gap-2 px-3 py-2 border-b border-border bg-card/60 text-xs">
        <div className="flex items-center gap-2 text-muted-foreground tabular-nums">
          <span>{blocks.length} blocks</span>
          <span>·</span>
          <span>{events.length} raw events</span>
          {totalThinkingTokens > 0 ? (
            <>
              <span>·</span>
              <span className="text-violet-300">{totalThinkingTokens.toLocaleString()} thinking tokens</span>
            </>
          ) : null}
        </div>
        <div className="inline-flex rounded-md border border-border overflow-hidden">
          <button
            type="button"
            onClick={() => setViewMode('pretty')}
            className={`px-2.5 py-0.5 text-[11px] font-medium transition-colors ${
              viewMode === 'pretty' ? 'bg-primary text-primary-foreground' : 'bg-card hover:bg-muted'
            }`}
          >
            Pretty
          </button>
          <button
            type="button"
            onClick={() => setViewMode('raw')}
            className={`px-2.5 py-0.5 text-[11px] font-medium transition-colors ${
              viewMode === 'raw' ? 'bg-primary text-primary-foreground' : 'bg-card hover:bg-muted'
            }`}
          >
            Raw
          </button>
        </div>
      </div>

      <div className="p-3 text-xs font-mono h-[28rem] overflow-y-auto space-y-2">
        {events.length === 0 ? (
          <p className="text-muted-foreground">Waiting for events…</p>
        ) : viewMode === 'pretty' ? (
          blocks.map(renderPrettyBlock)
        ) : (
          events.map((e, i) => (
            <div key={e.seq ?? i} className="border-b border-border/40 pb-1.5">
              <span className="text-muted-foreground">{formatTime(e.ts)}</span>{' '}
              <span className="font-semibold text-foreground">{e.type}</span>
              <pre className="ml-4 whitespace-pre-wrap break-words text-muted-foreground">
                {renderEventBody(e)}
              </pre>
            </div>
          ))
        )}
      </div>
    </div>
  );
}
