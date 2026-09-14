// SSE/WS event dedup against replay (F-learnings Task 6; the
// submittedEventIds pattern from OpenHands conversation-websocket-context).
//
// AEGIS SSE streams replay on reconnect via Last-Event-ID and the hub keeps
// a tail per run (R2) - after a reconnect the client WILL see events it has
// already rendered. AEGIS envelope events carry a strictly increasing seq
// within run_id (R2), so when seq is present it IS the identity. Events
// without seq fall back to a stable composite key (type | ts | data).

export interface DedupableEvent {
  seq?: number;
  type: string;
  ts: string;
  data?: unknown;
}

function stableStringify(value: unknown): string {
  try {
    return JSON.stringify(value) ?? 'undefined';
  } catch {
    return String(value);
  }
}

export function eventKey(e: DedupableEvent): string {
  if (typeof e.seq === 'number') return 'seq:' + e.seq;
  return e.type + '|' + e.ts + '|' + stableStringify(e.data);
}

// Bounded dedup set: keeps the most recent `capacity` keys so a long-lived
// console tab cannot grow the set without limit.
export class EventDedup {
  private seen = new Set<string>();
  private order: string[] = [];

  constructor(private capacity = 1000) {}

  // Returns true when the event is NEW (caller should render/forward it),
  // false when it is a replay.
  accept(e: DedupableEvent): boolean {
    const key = eventKey(e);
    if (this.seen.has(key)) return false;
    this.seen.add(key);
    this.order.push(key);
    if (this.order.length > this.capacity) {
      const oldest = this.order.shift();
      if (oldest !== undefined) this.seen.delete(oldest);
    }
    return true;
  }

  get size(): number {
    return this.seen.size;
  }
}
