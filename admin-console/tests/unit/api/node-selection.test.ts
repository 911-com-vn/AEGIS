import { describe, it, expect } from 'vitest';
import { NO_NODE, isHealthy, isNoNode, persistActiveNode, selectActiveNode } from '~/api/node-selection';
import type { NodeInfo } from '~/api/types';

const NOW = new Date('2026-09-14T12:00:00Z');
const node = (over: Partial<NodeInfo>): NodeInfo => ({
  id: 'node_x', status: 'active', region: 'hn1',
  last_heartbeat_at: '2026-09-14T11:59:50Z', active_runs: 0, ...over,
});

describe('selectActiveNode', () => {
  it('prefers a healthy node further down the list over a dead node first (healthy-first)', () => {
    const nodes = [node({ id: 'dead_first', status: 'offline', last_heartbeat_at: '2026-09-14T11:00:00Z' }), node({ id: 'healthy_second' })];
    const picked = selectActiveNode(nodes, { now: NOW });
    expect(isNoNode(picked)).toBe(false);
    expect((picked as NodeInfo).id).toBe('healthy_second');
  });

  it('prefers status active over an equally healthy standby', () => {
    const nodes = [node({ id: 'standby', status: 'standby' }), node({ id: 'active', status: 'active' })];
    const picked = selectActiveNode(nodes, { now: NOW });
    expect((picked as NodeInfo).id).toBe('active');
  });

  it('stale heartbeats are not healthy even when status says active', () => {
    const stale = node({ id: 'stale', status: 'active', last_heartbeat_at: '2026-09-14T11:40:00Z' });
    expect(isHealthy(stale, { now: NOW })).toBe(false);
    expect(selectActiveNode([stale], { now: NOW })).toBe(NO_NODE);
  });

  it('unparsable/absent heartbeat fails closed', () => {
    expect(isHealthy(node({ last_heartbeat_at: '' }), { now: NOW })).toBe(false);
  });

  it('a heartbeat far in the future (clock skew) is not fresh - fails closed', () => {
    const future = node({ id: 'skewed', status: 'active', last_heartbeat_at: '2026-09-14T12:10:00Z' }); // +10min vs NOW
    expect(isHealthy(future, { now: NOW })).toBe(false);
    expect(selectActiveNode([future], { now: NOW })).toBe(NO_NODE);
    // a heartbeat within the forward-skew window is tolerated
    const tinySkew = node({ id: 'ok', status: 'active', last_heartbeat_at: '2026-09-14T12:00:03Z' }); // +3s
    expect(isHealthy(tinySkew, { now: NOW })).toBe(true);
  });

  it('empty registry and all-dead registry return the NO_NODE sentinel', () => {
    expect(selectActiveNode([], { now: NOW })).toBe(NO_NODE);
    expect(selectActiveNode([node({ id: 'a', status: 'offline' }), node({ id: 'b', status: 'offline' })], { now: NOW })).toBe(NO_NODE);
  });
});

describe('persistActiveNode', () => {
  it('refuses the NO_NODE sentinel - it must never be persisted', () => {
    const writes: string[] = [];
    const spy = { setItem: (k: string) => writes.push(k) };
    expect(persistActiveNode(NO_NODE, spy)).toBe(false);
    expect(writes).toHaveLength(0);
  });

  it('persists a real node selection', () => {
    const writes: string[] = [];
    const spy = { setItem: (k: string) => writes.push(k) };
    expect(persistActiveNode(node({ id: 'node_1' }), spy)).toBe(true);
    expect(writes).toEqual(['aegis.active_node']);
  });
});
