// admin-console/src/lib/sync_wave_m.ts — F17-Δ23 Wave M UI/sync helpers:
// #373 optimistic sync cursor, #374 operator presence, #376 dynamic island priority.

export interface SyncCursorState {
  cursor: number;
  dirtyKeys: string[];
}

export function advanceSyncCursor(state: SyncCursorState, serverCursor: number): SyncCursorState {
  return {
    cursor: Math.max(state.cursor, serverCursor),
    dirtyKeys: serverCursor >= state.cursor ? [] : state.dirtyKeys,
  };
}

export function isOperatorOnline(lastSeenMs: number, nowMs: number, windowMs = 60_000): boolean {
  return nowMs - lastSeenMs <= windowMs;
}

export interface IslandCandidate {
  id: string;
  priority: 'error' | 'approval' | 'running' | 'info';
  label: string;
}

const ISLAND_RANK: Record<IslandCandidate['priority'], number> = {
  error: 0,
  approval: 1,
  running: 2,
  info: 3,
};

export function pickTopDynamicIsland(candidates: IslandCandidate[]): IslandCandidate | null {
  if (candidates.length === 0) return null;
  return [...candidates].sort((a, b) => ISLAND_RANK[a.priority] - ISLAND_RANK[b.priority])[0];
}
