import { describe, it, expect } from 'vitest';
import { EventDedup, eventKey } from '~/lib/event-dedup';

describe('EventDedup', () => {
  it('replayed seq events are accepted once, then rejected', () => {
    const d = new EventDedup();
    const e = { seq: 7, type: 'run.output.delta', ts: '2026-09-14T12:00:00Z', data: { n: 1 } };
    expect(d.accept(e)).toBe(true);
    expect(d.accept(e)).toBe(false);
    expect(d.accept(e)).toBe(false);
    expect(d.size).toBe(1);
  });

  it('distinct seq events all pass', () => {
    const d = new EventDedup();
    expect(d.accept({ seq: 1, type: 'a', ts: 't' })).toBe(true);
    expect(d.accept({ seq: 2, type: 'a', ts: 't' })).toBe(true);
    expect(d.accept({ seq: 3, type: 'a', ts: 't' })).toBe(true);
    expect(d.size).toBe(3);
  });

  it('events without seq fall back to a composite key', () => {
    const d = new EventDedup();
    const e = { type: 'run.note', ts: '2026-09-14T12:00:01Z', data: { text: 'hi' } };
    expect(d.accept(e)).toBe(true);
    expect(d.accept({ ...e })).toBe(false);
    expect(d.accept({ ...e, data: { text: 'other' } })).toBe(true);
    expect(d.size).toBe(2);
  });

  it('capacity is bounded - oldest keys are evicted', () => {
    const d = new EventDedup(2);
    expect(d.accept({ seq: 1, type: 'a', ts: 't' })).toBe(true);
    expect(d.accept({ seq: 2, type: 'a', ts: 't' })).toBe(true);
    expect(d.accept({ seq: 3, type: 'a', ts: 't' })).toBe(true);
    expect(d.size).toBe(2);
    // seq:1 was evicted - a very late replay of it passes again by design.
    expect(d.accept({ seq: 1, type: 'a', ts: 't' })).toBe(true);
  });

  it('eventKey prefers seq identity over content', () => {
    expect(eventKey({ seq: 5, type: 'a', ts: 'x', data: {} })).toBe('seq:5');
    expect(eventKey({ type: 'a', ts: 'x' })).toBe('a|x|undefined');
  });
});
