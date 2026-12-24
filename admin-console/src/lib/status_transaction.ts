/**
 * F17-Δ11 #144: Coalesce rapid SSE delta events into a single flushed batch.
 */
export function createStatusTransactionQueue<T>(onFlush: (batch: T[]) => void, delayMs = 16) {
  let pending: T[] = [];
  let timer: ReturnType<typeof setTimeout> | null = null;

  const flush = () => {
    timer = null;
    if (pending.length === 0) return;
    const batch = pending;
    pending = [];
    onFlush(batch);
  };

  return {
    push(item: T) {
      pending.push(item);
      if (!timer) {
        timer = setTimeout(flush, delayMs);
      }
    },
    flush,
    pendingCount: () => pending.length,
  };
}
