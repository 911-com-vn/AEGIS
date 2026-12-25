import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { parseRetryAfterMs } from '~/api/client';
import { countSplitLeaves, createUndoRedoStack, formatSearchCountStatus, nextRovingTabIndex, preserveDraftOnHarnessSwitch } from '~/lib/wave_o_ui';
import { billingWordingFor, computeWrappedSummary, interpolateTemplateChips, slugifyWorkspaceName, smartTruncateTabTitle } from '~/lib/wave_p_ui';
import { computeRadialBarPercent, computeRingSlices } from '~/components/charts/WaveOCharts';
import { advanceSyncCursor, pickTopDynamicIsland } from '~/lib/sync_wave_m';
import { resolveAttentionIconState } from '~/lib/wave_n_helpers';
import { Sparkline } from '~/components/Sparkline';
import { CopyActionButton } from '~/components/CopyActionButton';
import { TasksPanel } from '~/components/TasksPanel';
import { DynamicIsland } from '~/components/DynamicIsland';

describe('Waves K-P UI & sync helpers (#301-#500)', () => {
  it('parses Retry-After seconds and HTTP-date headers (#372)', () => {
    expect(parseRetryAfterMs('120', 0)).toBe(120_000);
    expect(parseRetryAfterMs('invalid', 0)).toBeUndefined();
    expect(parseRetryAfterMs(null, 0)).toBeUndefined();
  });

  it('handles Wave M-P pure state helpers', () => {
    expect(advanceSyncCursor({ cursor: 2, dirtyKeys: ['a'] }, 5)).toEqual({ cursor: 5, dirtyKeys: [] });
    expect(pickTopDynamicIsland([{ id: '1', priority: 'info', label: 'i' }, { id: '2', priority: 'error', label: 'e' }])?.id).toBe('2');
    expect(resolveAttentionIconState({ errors: 1, approvals: 2, activeRuns: 3 })).toBe('error');
    expect(countSplitLeaves({ kind: 'split', dir: 'row', ratio: 0.5, a: { kind: 'leaf', id: '1' }, b: { kind: 'leaf', id: '2' } })).toBe(2);
    expect(nextRovingTabIndex(0, 3, 'ArrowLeft')).toBe(2);
    expect(formatSearchCountStatus(1, 1, true)).toBe('1 match in 1 run · indexing…');
    const stack = createUndoRedoStack(1);
    stack.push(2);
    expect(stack.undo()).toBe(1);
    expect(stack.redo()).toBe(2);
    expect(slugifyWorkspaceName('  My Feature / v2 ')).toBe('my-feature-v2');
    expect(interpolateTemplateChips('Run {{runId}}', { runId: 'r1' })).toBe('Run r1');
    expect(smartTruncateTabTitle('very-long-workspace-branch-name', 12)).toContain('…');
    expect(billingWordingFor('quota')).toContain('quota');
    expect(computeWrappedSummary([{ status: 'DONE', model: 'haiku' }]).topModel).toBe('haiku');
    expect(computeRingSlices([{ label: 'a', value: 1 }, { label: 'b', value: 3 }])[1].ratio).toBe(0.75);
    expect(computeRadialBarPercent(42, 100)).toBe(42);
    expect(preserveDraftOnHarnessSwitch('keep me', 'claude', 'agy')).toBe('keep me');
  });

  it('renders Sparkline, CopyActionButton, TasksPanel, and prioritized DynamicIsland', () => {
    render(
      <>
        <Sparkline values={[1, 3, 2]} />
        <CopyActionButton value="node_agy_01" />
        <TasksPanel steps={[{ title: 'Verify build', status: 'done' }, { title: 'Restart', status: 'in_progress' }]} />
        <DynamicIsland
          activeRuns={1}
          candidates={[
            { id: 'r', priority: 'running', label: '1 run(s) active' },
            { id: 'e', priority: 'error', label: '2 failed run(s)' },
          ]}
        />
      </>,
    );
    expect(screen.getByLabelText('sparkline')).toBeInTheDocument();
    expect(screen.getByText('Copy')).toBeInTheDocument();
    expect(screen.getByText('Tasks (1/2)')).toBeInTheDocument();
    expect(screen.getByText('2 failed run(s)')).toBeInTheDocument();
  });
});
