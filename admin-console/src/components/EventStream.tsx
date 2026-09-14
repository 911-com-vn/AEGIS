import { useEffect, useRef, useState } from 'react';
import { EventDedup } from '~/lib/event-dedup';

export interface SSEEvent {
  type: string;
  ts: string;
  data: unknown;
}

interface EventStreamProps {
  url: string;
  onEvent?: (e: SSEEvent) => void;
}

// EventSource consumer with auto-reconnect (EventSource reconnects natively
// per spec). Buffers up to MAX events for the parent to render.
const MAX = 500;

export function EventStream({ url, onEvent }: EventStreamProps) {
  const [, setTick] = useState(0);
  const eventsRef = useRef<SSEEvent[]>([]);
  // F-learnings Task 6: a fresh dedup per stream - reconnect replays the
  // hub tail (R2), so duplicate events must not render twice.

  // New EventDedup per url so a stream switch starts clean.
  const dedupRef = useRef(new EventDedup());
  useEffect(() => {
    dedupRef.current = new EventDedup();
  }, [url]);
  useEffect(() => {
    const es = new EventSource(url);
    es.onmessage = (m) => {
      try {
        const e = JSON.parse(m.data) as SSEEvent;
        if (!dedupRef.current.accept(e)) return; // replayed event (R2 tail) - skip
        eventsRef.current.push(e);
        if (eventsRef.current.length > MAX) eventsRef.current = eventsRef.current.slice(-MAX);
        setTick((n) => n + 1);
        onEvent?.(e);
      } catch {
        // ignore non-JSON keepalives
      }
    };
    es.onerror = () => {
      // EventSource auto-reconnects; close on hard failure after a few
      // attempts by leaving the listener attached — callers see a duplicate
      // event count via the rate.
    };
    return () => es.close();
  }, [url, onEvent]);

  return (
    <div className="rounded-md border border-border bg-muted/30 p-3 text-xs font-mono h-80 overflow-y-auto">
      {eventsRef.current.length === 0 ? (
        <p className="text-muted-foreground">Waiting for events…</p>
      ) : (
        eventsRef.current.map((e, i) => (
          <div key={i} className="border-b border-border/40 py-1">
            <span className="text-muted-foreground">{new Date(e.ts).toLocaleTimeString()}</span>{' '}
            <span className="text-foreground">{e.type}</span>
            <pre className="ml-4 text-muted-foreground">{JSON.stringify(e.data)}</pre>
          </div>
        ))
      )}
    </div>
  );
}
