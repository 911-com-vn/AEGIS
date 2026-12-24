import { describe, expect, it } from 'vitest';
import { render, screen } from '@testing-library/react';
import { composedCommandScore } from '~/lib/quick_open';
import { clampSidebarWidth, SIDEBAR_MAX, SIDEBAR_MIN } from '~/hooks/useSidebarResize';
import { extractLinkAndFileRefs, slidingTabOffset, syncMenuActiveIndex } from '~/lib/wave_f_primitives';
import { computeFunnelStages, computeGanttBars, parseChatChartSpec } from '~/components/charts/WaveGCharts';
import { classifySshRecoveryHint, detectHistorySwipe, detectTextDirection, nextVimIndex } from '~/lib/wave_g_ui';
import { formatDurationMs, formatTokenCount, formatUSD } from '~/lib/chart_format';
import { t } from '~/i18n/messages';
import { RadialProgress } from '~/components/RadialProgress';
import { NativeChatRecoveryBanner } from '~/components/NativeChatRecoveryBanner';
import { MemoryRouter } from 'react-router-dom';

describe('Wave F-G UI primitives (#201-#250)', () => {
  it('ranks composed quick-open matches with aliases and recency boost', () => {
    const nodes = { to: '/admin/nodes', label: 'Nodes', category: 'screen' as const, aliases: ['workers', 'models'] };
    const runs = { to: '/admin/runs', label: 'Runs', category: 'screen' as const, aliases: ['jobs'] };
    expect(composedCommandScore('models', nodes)).toBeGreaterThan(0);
    expect(composedCommandScore('models', runs)).toBe(0);
    expect(composedCommandScore('', runs, ['/admin/runs'])).toBeGreaterThan(composedCommandScore('', nodes, ['/admin/runs']));
  });

  it('clamps sidebar widths and computes menu/tab/vim offsets', () => {
    expect(clampSidebarWidth(50)).toBe(SIDEBAR_MIN);
    expect(clampSidebarWidth(999)).toBe(SIDEBAR_MAX);
    expect(syncMenuActiveIndex(0, 3, -1)).toBe(2);
    expect(slidingTabOffset(2, [40, 60, 80])).toEqual({ left: 100, width: 80 });
    expect(nextVimIndex('j', 0, 3)).toBe(1);
    expect(nextVimIndex('G', 0, 3)).toBe(2);
  });

  it('formats metrics, extracts refs, validates chart specs, and translates i18n keys', () => {
    expect(formatUSD(1.5)).toBe('$1.50');
    expect(formatDurationMs(65_000)).toBe('1m 5s');
    expect(formatTokenCount(12_400)).toBe('12.4k');
    expect(extractLinkAndFileRefs('see https://example.com and src/app.ts')).toEqual([
      { kind: 'url', value: 'https://example.com' },
      { kind: 'file', value: 'src/app.ts' },
    ]);
    expect(detectTextDirection('مرحبا world')).toBe('rtl');
    expect(detectHistorySwipe(80, 10)).toBe('back');
    expect(classifySshRecoveryHint('Host key verification failed')).toContain('known_hosts');
    expect(computeGanttBars([{ id: 'a', label: 'a', startMs: 0, endMs: 100 }])[0].widthPct).toBe(100);
    expect(computeFunnelStages([{ label: 'q', count: 10 }, { label: 'd', count: 4 }])[1].ratio).toBe(0.4);
    expect(parseChatChartSpec({ kind: 'bar', labels: ['a'], values: [1] })?.kind).toBe('bar');
    expect(parseChatChartSpec({ kind: 'bar', labels: ['a'], values: [1, 2] })).toBeNull();
    expect(t('vi', 'nav.system')).toBe('Hệ thống');
  });

  it('renders RadialProgress and NativeChatRecoveryBanner for interrupted runs', () => {
    render(
      <MemoryRouter>
        <RadialProgress value={3} max={10} />
        <NativeChatRecoveryBanner status="ORPHANED" runId="run_test" />
      </MemoryRouter>,
    );
    expect(screen.getByText('3')).toBeInTheDocument();
    expect(screen.getByText(/Session interrupted \(ORPHANED\)/)).toBeInTheDocument();
  });
});
