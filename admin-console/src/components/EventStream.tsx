import { useEffect, useRef, useState } from 'react';
import { EventDedup } from '~/lib/event-dedup';
import { createStatusTransactionQueue } from '~/lib/status_transaction';
import { isGroupedWithPrevious, paneSurfacePolarity } from '~/lib/ui_ux_wave_b';
import { extractLinkAndFileRefs } from '~/lib/wave_f_primitives';
import { isSafeVisualCardHTML, sanitizeVisualCardHTML } from '~/lib/visual_card';
import { groupEventsByDay } from '~/lib/wave_o_ui';
import { detectTextDirection } from '~/lib/wave_g_ui';
import { parseChatChartSpec } from '~/components/charts/WaveGCharts';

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

// EventSource consumer with auto-reconnect (EventSource reconnects natively
// per spec). Buffers up to MAX events for the parent to render.
const MAX = 500;

const EVENT_TYPES = [
  // Catch-all for unnamed SSE messages
  'message',
  // Native node-daemon envelope event types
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
  // Namespaced run.* event types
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

function formatTime(e: SSEEvent): string {
  const raw = e.ts || e.occurred_at;
  if (!raw) return '—';
  const ms = Date.parse(raw);
  if (Number.isNaN(ms)) return '—';
  return new Date(ms).toLocaleTimeString();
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
  const eventsRef = useRef<SSEEvent[]>([]);
  // F-learnings Task 6: a fresh dedup per stream - reconnect replays the
  // hub tail (R2), so duplicate events must not render twice.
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
    // The gateway frames every event with an `event:` line (`auth_probe`,
    // `stdout`, `completed`, `run.output.delta`, ...), and the browser
    // dispatches NAMED events only to matching addEventListener handlers.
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
        // Flush low-volume streams immediately; coalesce high-rate bursts over 16ms.
        if (eventsRef.current.length < 20) {
          txQueue.flush();
        }
      } catch {
        // ignore non-JSON keepalives
      }
    };
    EVENT_TYPES.forEach((t) => es.addEventListener(t, onEvt as EventListener));
    es.onerror = () => {
      // EventSource auto-reconnects natively.
    };
    return () => {
      txQueue.flush();
      es.close();
    };
  }, [url]);

// F17-Δ22 #474: Group consecutive same-type noisy events (activity-group-timeline).
function groupConsecutiveEvents(events: SSEEvent[]): Array<{ kind: 'single'; event: SSEEvent; idx: number } | { kind: 'group'; type: string; events: SSEEvent[]; startIdx: number }> {
  const out: Array<{ kind: 'single'; event: SSEEvent; idx: number } | { kind: 'group'; type: string; events: SSEEvent[]; startIdx: number }> = [];
  for (let i = 0; i < events.length; i += 1) {
    const ev = events[i];
    const prev = out[out.length - 1];
    if (prev && (ev.type === 'stdout' || ev.type === 'run.tool.invoked')) {
      if (prev.kind === 'group' && prev.type === ev.type) {
        prev.events.push(ev);
        continue;
      }
      if (prev.kind === 'single' && prev.event.type === ev.type) {
        out[out.length - 1] = { kind: 'group', type: ev.type, events: [prev.event, ev], startIdx: prev.idx };
        continue;
      }
    }
    out.push({ kind: 'single', event: ev, idx: i });
  }
  return out;
}

  const grouped = groupConsecutiveEvents(eventsRef.current);
  const dayBuckets = groupEventsByDay(eventsRef.current);
  const multiDay = Object.keys(dayBuckets).length > 1;
  const polarity = paneSurfacePolarity(248, 250, 252);

  return (
    <div
      data-polarity={polarity}
      className="rounded-md border border-border bg-muted/30 p-3 text-xs font-mono h-[28rem] overflow-y-auto"
    >
      {grouped.length === 0 ? (
        <p className="text-muted-foreground">Waiting for events…</p>
      ) : (
        grouped.map((g, gIdx) => {
          if (g.kind === 'group' && g.events.length >= 3) {
            return (
              <details key={`grp-${g.startIdx}`} className="border-b border-border/40 py-1.5">
                <summary className="cursor-pointer text-foreground font-semibold">
                  {formatTime(g.events[0])} {g.type} ({g.events.length} events)
                </summary>
                {g.events.map((e, j) => (
                  <pre
                    key={e.seq ?? `${g.startIdx}-${j}`}
                    dir={detectTextDirection(renderEventBody(e))}
                    className="ml-4 whitespace-pre-wrap break-words text-muted-foreground"
                  >
                    {renderEventBody(e)}
                  </pre>
                ))}
              </details>
            );
          }
          const list = g.kind === 'single' ? [g.event] : g.events;
          return list.map((e, j) => {
            const flatIdx = g.kind === 'single' ? g.idx : g.startIdx + j;
            const prevEv = flatIdx > 0 ? eventsRef.current[flatIdx - 1] : undefined;
            const groupedTurn = isGroupedWithPrevious(
              prevEv as { sender?: string; turn_id?: string } | undefined,
              e as { sender?: string; turn_id?: string },
            );
            const curDay = e.ts ? e.ts.slice(0, 10) : '';
            const prevDay = prevEv?.ts ? prevEv.ts.slice(0, 10) : '';
            const showDayHeader = multiDay && curDay && curDay !== prevDay && curDay !== 'unknown';
            const bodyText = renderEventBody(e);
            const refs = extractLinkAndFileRefs(bodyText);
            const chartSpec = parseChatChartSpec((e as { chart?: unknown }).chart);
            const cardHtml = typeof (e as { visual_card_html?: unknown }).visual_card_html === 'string'
              ? ((e as { visual_card_html?: string }).visual_card_html ?? '')
              : '';
            return (
              <div
                key={e.seq ?? `${gIdx}-${j}`}
                className={groupedTurn ? 'py-1 pl-2 border-l-2 border-primary/30' : 'border-b border-border/40 py-1.5'}
              >
                {showDayHeader ? (
                  <div className="text-[10px] uppercase tracking-wider text-muted-foreground py-1">
                    {curDay}
                  </div>
                ) : null}
                {!groupedTurn ? (
                  <>
                    <span className="text-muted-foreground">{formatTime(e)}</span>{' '}
                    <span className="font-semibold text-foreground">{e.type}</span>
                  </>
                ) : null}
                <pre
                  dir={detectTextDirection(bodyText)}
                  className="ml-4 whitespace-pre-wrap break-words text-muted-foreground"
                >
                  {bodyText}
                </pre>
                {cardHtml ? (
                  isSafeVisualCardHTML(cardHtml) ? (
                    <div
                      data-slot="visual-card"
                      className="ml-4 mt-1 rounded border border-border bg-background p-2 text-foreground"
                      dangerouslySetInnerHTML={{ __html: sanitizeVisualCardHTML(cardHtml) }}
                    />
                  ) : (
                    <span className="ml-4 text-[10px] text-destructive">Blocked unsafe visual card HTML</span>
                  )
                ) : null}
                {chartSpec ? (
                  <div data-slot="chat-chart" className="ml-4 mt-1 rounded border border-border bg-background p-2">
                    {chartSpec.title ? <div className="text-[11px] font-semibold mb-1">{chartSpec.title}</div> : null}
                    <div className="space-y-1">
                      {chartSpec.labels.map((lbl, idx) => {
                        const maxVal = Math.max(...chartSpec.values, 1);
                        const pct = Math.max(2, Math.round((chartSpec.values[idx] / maxVal) * 100));
                        return (
                          <div key={`${lbl}-${idx}`} className="flex items-center gap-2 text-[10px]">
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
                  <div className="ml-4 mt-1 flex flex-wrap gap-1">
                    {refs.slice(0, 4).map((r, rIdx) => (
                      <span
                        key={`${r.kind}-${rIdx}`}
                        className="rounded border border-border bg-background px-1.5 py-0.5 text-[10px] text-muted-foreground"
                      >
                        {r.kind}: {r.value}
                      </span>
                    ))}
                  </div>
                ) : null}
              </div>
            );
          });
        })
      )}
    </div>
  );
}
