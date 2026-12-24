import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { formatShortcut } from '../../src/components/ShortcutKeyCombo';
import { feedbackModeForDuration } from '../../src/lib/ui_feedback';
import { createChunkedStore } from '../../src/store/chunked';
import { createStatusTransactionQueue } from '../../src/lib/status_transaction';
import { HostRuntimeBadge } from '../../src/components/HostRuntimeBadge';
import { UiBlockCard, UiBlockClosedRow } from '../../src/components/UiBlockCard';
import {
  paneSurfacePolarity,
  formatRollingPrice,
  findTypeAheadIndex,
  nextModalMountState,
  isGroupedWithPrevious,
  toastLayerZIndex,
} from '../../src/lib/ui_ux_wave_b';

describe('Wave A & B UI suite (#101–#150)', () => {
  it('formats platform shortcuts and duration-matched feedback', () => {
    expect(formatShortcut(['Mod', 'K'], true)).toBe('⌘K');
    expect(formatShortcut(['Mod', 'K'], false)).toBe('Ctrl+K');
    expect(feedbackModeForDuration(50)).toBe('none');
    expect(feedbackModeForDuration(500)).toBe('disabled');
    expect(feedbackModeForDuration(1500)).toBe('spinner');
    expect(feedbackModeForDuration(4000)).toBe('stage');
  });

  it('notifies only keyed chunked-store subscribers and batches transactions', () => {
    const store = createChunkedStore({ a: 1, b: 2 });
    let aHits = 0;
    let bHits = 0;
    store.subscribe('a', () => { aHits += 1; });
    store.subscribe('b', () => { bHits += 1; });
    store.set('a', 99);
    expect(aHits).toBe(1);
    expect(bHits).toBe(0);

    const flushes: number[][] = [];
    const tx = createStatusTransactionQueue<number>((b) => flushes.push(b), 5);
    tx.push(1); tx.push(2); tx.flush();
    expect(flushes).toEqual([[1, 2]]);
  });

  it('renders UiBlockCard, closed row, and HostRuntimeBadge', () => {
    render(
      <div>
        <UiBlockCard title="Permission" stepLabel="1 of 2" detail="Allow read?" />
        <UiBlockClosedRow title="Permission" answer="Allowed" />
        <HostRuntimeBadge labels={['docker', 'acp']} />
      </div>,
    );
    expect(screen.getByText('1 of 2')).toBeInTheDocument();
    expect(screen.getByText('Allowed')).toBeInTheDocument();
    expect(screen.getByText(/Docker · ACP/)).toBeInTheDocument();
  });

  it('covers Wave B UX helpers', () => {
    expect(paneSurfacePolarity(255, 255, 255)).toBe('light');
    expect(paneSurfacePolarity(10, 10, 15)).toBe('dark');
    expect(formatRollingPrice(0.0023)).toBe('$0.0023');
    expect(formatRollingPrice(1.5)).toBe('$1.50');
    expect(findTypeAheadIndex(['sonnet', 'opus', 'haiku'], 'op')).toBe(1);
    expect(nextModalMountState(false, false)).toEqual({ mounted: false, visible: false });
    expect(nextModalMountState(true, false)).toEqual({ mounted: true, visible: false });
    expect(isGroupedWithPrevious({ sender: 'a', turn_id: 't1' }, { sender: 'a', turn_id: 't1' })).toBe(true);
    expect(toastLayerZIndex(true)).toBeGreaterThan(toastLayerZIndex(false));
  });
});
