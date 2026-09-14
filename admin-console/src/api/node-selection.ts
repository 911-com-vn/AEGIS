// Healthy-first active-node selection for the admin console
// (F-learnings Task 5, learned from OpenHands backend-registry active-store).
//
// Two OpenHands lessons are enforced here:
//   1. Healthy-first selection - a dead node at index 0 must never become the
//      active node just because it is listed first; consult freshness and
//      prefer a healthy node further down the list.
//   2. The NO_NODE sentinel must NEVER be persisted - callers check isNoNode
//      before reading fields, and persistActiveNode is the only sanctioned
//      writer and refuses the sentinel outright.

import type { NodeInfo } from './types';

export const NO_NODE_ID = 'no-node';

// Sentinel returned when the registry has no usable node. It must never be
// persisted, and callers must check isNoNode() before interpreting fields.
export const NO_NODE: NodeInfo = {
  id: NO_NODE_ID,
  status: 'offline',
  region: '',
  last_heartbeat_at: '',
  active_runs: 0,
};

export function isNoNode(node: NodeInfo): boolean {
  return node.id === NO_NODE_ID;
}

export interface NodeSelectionOptions {
  now?: Date;
  freshnessMs?: number; // default 30s: two missed 10s heartbeats
  // forwardSkewMs tolerates a small clock-skew on the node; a heartbeat this
  // far in the future is never treated as fresh (fail closed).
  forwardSkewMs?: number;
}

// A node is healthy when it is not offline AND its heartbeat is fresh.
// An unparsable/absent heartbeat is never healthy, and a heartbeat stamped
// more than the forward-skew window in the future (clock skew) is not
// trustworthy either - both fail closed.
export function isHealthy(node: NodeInfo, opts?: NodeSelectionOptions): boolean {
  const ts = Date.parse(node.last_heartbeat_at);
  if (Number.isNaN(ts)) return false;
  const nowMs = opts?.now?.getTime() ?? Date.now();
  const freshnessMs = opts?.freshnessMs ?? 30_000;
  const forwardSkewMs = opts?.forwardSkewMs ?? 5_000;
  const age = nowMs - ts;
  return node.status !== 'offline' && age >= -forwardSkewMs && age <= freshnessMs;
}

// Pick the node the console should treat as active. Order:
//   1. healthy + status 'active' (accepting dispatch)
//   2. any healthy node
//   3. NO_NODE sentinel (never persisted - see persistActiveNode)
export function selectActiveNode(nodes: NodeInfo[], opts?: NodeSelectionOptions): NodeInfo | typeof NO_NODE {
  const healthy = nodes.filter((n) => isHealthy(n, opts));
  if (healthy.length === 0) return NO_NODE;
  return healthy.find((n) => n.status === 'active') ?? healthy[0];
}

// The ONLY sanctioned persistence writer for the active node. Refuses the
// sentinel so a no-node state can never be stored and later mistaken for a
// real selection. Returns false when the write was refused/failed.
export function persistActiveNode(node: NodeInfo, storage: Pick<Storage, 'setItem'> = localStorage): boolean {
  if (isNoNode(node)) return false;
  try {
    storage.setItem('aegis.active_node', JSON.stringify(node));
    return true;
  } catch {
    return false;
  }
}

// Reader paired with persistActiveNode (the persisted key is a real
// write+read contract, not a one-way write). Returns null when the key is
// absent, holds the NO_NODE sentinel, or fails to parse.
export function readActiveNode(storage: Pick<Storage, 'getItem'> = localStorage): NodeInfo | null {
  try {
    const raw = storage.getItem('aegis.active_node');
    if (!raw) return null;
    const parsed = JSON.parse(raw) as NodeInfo;
    if (isNoNode(parsed)) return null;
    return parsed;
  } catch {
    return null;
  }
}
