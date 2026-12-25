// admin-console/src/lib/wave_o_ui.ts — F17-Δ25 Wave O UI P1 helpers (#401..#491).

export type SplitNode =
  | { kind: 'leaf'; id: string }
  | { kind: 'split'; dir: 'row' | 'col'; ratio: number; a: SplitNode; b: SplitNode };

export function countSplitLeaves(node: SplitNode): number {
  if (node.kind === 'leaf') return 1;
  return countSplitLeaves(node.a) + countSplitLeaves(node.b);
}

export function visibleTabOverflow<T>(tabs: T[], maxVisible: number): { visible: T[]; overflow: T[] } {
  const cap = Math.max(1, maxVisible);
  return { visible: tabs.slice(0, cap), overflow: tabs.slice(cap) };
}

export function nextRovingTabIndex(current: number, length: number, key: string): number {
  if (length <= 0) return -1;
  if (key === 'ArrowRight' || key === 'ArrowDown') return (current + 1) % length;
  if (key === 'ArrowLeft' || key === 'ArrowUp') return (current - 1 + length) % length;
  if (key === 'Home') return 0;
  if (key === 'End') return length - 1;
  return current;
}

export function formatSearchCountStatus(matches: number, containers: number, indexing = false): string {
  const base = `${matches} match${matches === 1 ? '' : 'es'} in ${containers} run${containers === 1 ? '' : 's'}`;
  return indexing ? `${base} · indexing…` : base;
}

export function createUndoRedoStack<T>(initial: T) {
  let past: T[] = [];
  let present = initial;
  let future: T[] = [];
  return {
    get: () => present,
    push(next: T) {
      past = [...past, present];
      present = next;
      future = [];
    },
    undo() {
      if (past.length === 0) return present;
      future = [present, ...future];
      present = past[past.length - 1];
      past = past.slice(0, -1);
      return present;
    },
    redo() {
      if (future.length === 0) return present;
      past = [...past, present];
      present = future[0];
      future = future.slice(1);
      return present;
    },
  };
}

export function groupEventsByDay<T extends { ts?: string }>(items: T[]): Record<string, T[]> {
  const out: Record<string, T[]> = {};
  for (const item of items) {
    const day = item.ts ? item.ts.slice(0, 10) : 'unknown';
    (out[day] ??= []).push(item);
  }
  return out;
}

export function formatCleanupBytes(bytes: number): string {
  if (bytes >= 1024 ** 3) return `${(bytes / 1024 ** 3).toFixed(1)} GB`;
  if (bytes >= 1024 ** 2) return `${(bytes / 1024 ** 2).toFixed(1)} MB`;
  if (bytes >= 1024) return `${Math.round(bytes / 1024)} KB`;
  return `${bytes} B`;
}

// #428: Preserve unsent prompt draft when switching agent harness/engine.
export function preserveDraftOnHarnessSwitch(
  draft: string,
  _prevEngine: string,
  _nextEngine: string,
): string {
  return draft;
}
