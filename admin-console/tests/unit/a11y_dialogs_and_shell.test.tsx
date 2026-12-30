import { useState } from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AppShell } from '~/components/AppShell';
import { ConfirmDialog } from '~/components/ConfirmDialog';
import { DynamicIsland } from '~/components/DynamicIsland';
import { MobileBottomNav } from '~/components/MobileBottomNav';
import { AutomationsTab } from '~/components/factory/AutomationsTab';
import { useAuthStore } from '~/api/client';
import * as runsApi from '~/api/runs';
import * as nodesApi from '~/api/nodes';
import * as systemApi from '~/api/system';
import * as searchInboxApi from '~/api/search_inbox';
import * as factoriesApi from '~/api/factories';

vi.mock('~/api/runs');
vi.mock('~/api/nodes');
vi.mock('~/api/system');
vi.mock('~/api/search_inbox');
vi.mock('~/api/factories', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/factories')>();
  return {
    ...actual,
    listFactoryAutomations: vi.fn(),
    listFactoryIntegrations: vi.fn(),
    listIntegrationDeliveries: vi.fn(),
  };
});

function renderWithProviders(ui: React.ReactElement) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter>{ui}</MemoryRouter>
    </QueryClientProvider>,
  );
}

function renderShell(initialEntry = '/admin/nodes') {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  });
  return render(
    <QueryClientProvider client={qc}>
      <MemoryRouter initialEntries={[initialEntry]}>
        <Routes>
          <Route path="/admin" element={<AppShell />}>
            <Route path="nodes" element={<div>Nodes Page</div>} />
          </Route>
        </Routes>
      </MemoryRouter>
    </QueryClientProvider>,
  );
}

function ConfirmDialogHarness({
  requireConfirmText,
  confirmDisabled = false,
}: {
  requireConfirmText?: string;
  confirmDisabled?: boolean;
}) {
  const [open, setOpen] = useState(false);
  const [tick, setTick] = useState(0);
  return (
    <div>
      <button type="button" onClick={() => setOpen(true)}>
        Open dialog
      </button>
      <button type="button" onClick={() => setTick((n) => n + 1)}>
        Bump parent ({tick})
      </button>
      <ConfirmDialog
        open={open}
        title="Confirm action"
        description="Proceed?"
        confirmLabel="Confirm"
        cancelLabel="Cancel"
        requireConfirmText={requireConfirmText}
        confirmDisabled={confirmDisabled}
        onConfirm={() => setOpen(false)}
        onCancel={() => setOpen(false)}
      />
    </div>
  );
}

describe('PR 2 — a11y dialogs and shell', () => {
  const origMatchMedia = window.matchMedia;
  const origInnerWidth = window.innerWidth;

  beforeEach(() => {
    vi.clearAllMocks();
    window.localStorage.clear();
    useAuthStore.getState().setToken('tok_test', 'admin@aegis.local');
    vi.mocked(runsApi.getAttention).mockResolvedValue({
      items: [],
      counts: { approvals: 0, failed_runs: 0, total: 0 },
    });
    vi.mocked(nodesApi.listNodes).mockResolvedValue({ items: [] });
    vi.mocked(systemApi.updatePresence).mockResolvedValue({ ok: true } as never);
    vi.mocked(searchInboxApi.searchWorkspace).mockResolvedValue({ query: '', items: [] });
  });

  afterEach(() => {
    window.matchMedia = origMatchMedia;
    Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: origInnerWidth });
  });

  it('ConfirmDialog without requireConfirmText moves focus inside, traps Tab (including single focusable), ignores parent re-render onCancel, closes on Escape, and restores focus', () => {
    const { rerender } = render(<ConfirmDialogHarness />);
    const opener = screen.getByRole('button', { name: 'Open dialog' });
    opener.focus();
    expect(opener).toHaveFocus();

    fireEvent.click(opener);
    const dialog = screen.getByRole('alertdialog', { name: 'Confirm action' });
    const cancelBtn = within(dialog).getByRole('button', { name: 'Cancel' });
    const confirmBtn = within(dialog).getByRole('button', { name: 'Confirm' });
    expect(cancelBtn).toHaveFocus();

    // Tab cycles Cancel -> Confirm -> Cancel
    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(confirmBtn).toHaveFocus();
    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(cancelBtn).toHaveFocus();
    fireEvent.keyDown(dialog, { key: 'Tab', shiftKey: true });
    expect(confirmBtn).toHaveFocus();

    // Parent re-renders with new inline onCancel arrow: focus remains on Confirm
    fireEvent.click(screen.getByRole('button', { name: /Bump parent/ }));
    expect(confirmBtn).toHaveFocus();

    // Escape closes and restores focus to opener
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument();
    expect(opener).toHaveFocus();

    // Single-focusable case when Confirm is disabled
    rerender(<ConfirmDialogHarness confirmDisabled />);
    opener.focus();
    fireEvent.click(opener);
    const singleDialog = screen.getByRole('alertdialog', { name: 'Confirm action' });
    const onlyCancel = within(singleDialog).getByRole('button', { name: 'Cancel' });
    expect(onlyCancel).toHaveFocus();
    fireEvent.keyDown(singleDialog, { key: 'Tab' });
    expect(onlyCancel).toHaveFocus();
    fireEvent.keyDown(singleDialog, { key: 'Tab', shiftKey: true });
    expect(onlyCancel).toHaveFocus();
  });

  it('ConfirmDialog with requireConfirmText focuses confirm Input on open, traps Tab, and restores opener focus', () => {
    render(<ConfirmDialogHarness requireConfirmText="APPROVE apr_1" />);
    const opener = screen.getByRole('button', { name: 'Open dialog' });
    opener.focus();
    fireEvent.click(opener);

    const dialog = screen.getByRole('alertdialog', { name: 'Confirm action' });
    const input = within(dialog).getByLabelText('Confirmation text');
    const cancelBtn = within(dialog).getByRole('button', { name: 'Cancel' });
    const confirmBtn = within(dialog).getByRole('button', { name: 'Confirm' });

    expect(input).toHaveFocus();
    expect(confirmBtn).toBeDisabled();

    // While Confirm is disabled, Tab cycles Input <-> Cancel
    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(cancelBtn).toHaveFocus();
    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(input).toHaveFocus();

    // Typing confirmation text enables Confirm and includes it in Tab trap
    fireEvent.change(input, { target: { value: 'APPROVE apr_1' } });
    expect(confirmBtn).toBeEnabled();
    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(cancelBtn).toHaveFocus();
    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(confirmBtn).toHaveFocus();
    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(input).toHaveFocus();

    fireEvent.keyDown(window, { key: 'Escape' });
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument();
    expect(opener).toHaveFocus();
  });

  it('QuickOpenPalette inside AppShell traps Tab/Shift+Tab from input and buttons, closes on Escape, and restores opener focus', () => {
    renderShell();
    const opener = screen.getByRole('button', { name: /Quick open/i });
    opener.focus();
    expect(opener).toHaveFocus();

    fireEvent.click(opener);
    const dialog = screen.getByRole('dialog', { name: 'Quick open' });
    const input = within(dialog).getByPlaceholderText(/Jump to screen/i);
    const buttons = within(dialog).getAllByRole('button');
    expect(input).toHaveFocus();
    expect(buttons.length).toBeGreaterThan(1);

    // Tab from input moves to first button inside dialog
    fireEvent.keyDown(input, { key: 'Tab' });
    expect(buttons[0]).toHaveFocus();

    // Shift+Tab from input wraps to last button inside dialog
    input.focus();
    fireEvent.keyDown(input, { key: 'Tab', shiftKey: true });
    expect(buttons[buttons.length - 1]).toHaveFocus();

    // Tab from last button wraps back to input
    fireEvent.keyDown(buttons[buttons.length - 1], { key: 'Tab' });
    expect(input).toHaveFocus();

    // Escape closes and restores focus to Quick open button
    fireEvent.keyDown(input, { key: 'Escape' });
    expect(screen.queryByRole('dialog', { name: 'Quick open' })).not.toBeInTheDocument();
    expect(opener).toHaveFocus();
  });

  it('AutomationsTab fire dialog moves focus inside, traps Tab, closes on Escape, and restores focus to Kích hoạt trigger', async () => {
    vi.mocked(factoriesApi.listFactoryAutomations).mockResolvedValue({
      items: [
        {
          automation_id: 'auto_1',
          name: 'pr-triage',
          display_name: 'Đánh giá PR',
          trigger_index: 0,
          enabled: true,
          trigger_kind: 'webhook',
          trigger_spec: { provider: 'github', event: 'pull_request' },
          target_worker: 'reviewer',
          last_status: 'published',
        },
      ],
    });
    vi.mocked(factoriesApi.listFactoryIntegrations).mockResolvedValue({ items: [] });
    vi.mocked(factoriesApi.listIntegrationDeliveries).mockResolvedValue({ items: [] });

    renderWithProviders(
      <AutomationsTab
        factory={{
          id: 'fac_1',
          workspace_id: 'ws_default',
          name: 'Demo',
          alias: 'demo',
          source: 'managed',
          sync_mode: 'manual',
          created_by: 'usr_1',
          created_at: '2026-12-25T00:00:00Z',
          updated_at: '2026-12-25T00:00:00Z',
        }}
      />,
    );

    const fireBtn = await screen.findByRole('button', { name: 'Kích hoạt' });
    fireBtn.focus();
    expect(fireBtn).toHaveFocus();

    fireEvent.click(fireBtn);
    const dialog = screen.getByRole('dialog', { name: 'Kích hoạt Đánh giá PR' });
    const closeBtn = within(dialog).getByRole('button', { name: 'Đóng' });
    const submitBtn = within(dialog).getByRole('button', { name: 'Thực thi Fire' });
    expect(closeBtn).toHaveFocus();

    // Shift+Tab from first focusable wraps to last focusable; Tab wraps back to first
    fireEvent.keyDown(dialog, { key: 'Tab', shiftKey: true });
    expect(submitBtn).toHaveFocus();
    fireEvent.keyDown(dialog, { key: 'Tab' });
    expect(closeBtn).toHaveFocus();

    // Escape closes and restores focus to Kích hoạt button
    fireEvent.keyDown(dialog, { key: 'Escape' });
    await waitFor(() => expect(screen.queryByRole('dialog')).not.toBeInTheDocument());
    expect(fireBtn).toHaveFocus();
  });

  it('AttentionBadge exposes accessible pending approvals and failed runs context', async () => {
    vi.mocked(runsApi.getAttention).mockResolvedValue({
      items: [],
      counts: { approvals: 2, failed_runs: 1, total: 3 },
    });

    renderShell();
    const badge = await screen.findByLabelText('3 pending approvals and failed runs');
    expect(badge).toHaveTextContent('3 pending approvals and failed runs');
  });

  it('MobileBottomNav, DynamicIsland, main padding, and AppShell isNarrow work with matchMedia mocked and unmocked', () => {
    // 1. MobileBottomNav solid background without backdrop-blur-md
    const { unmount: unmountNav } = render(
      <MemoryRouter initialEntries={['/admin/approvals']}>
        <MobileBottomNav />
      </MemoryRouter>,
    );
    const nav = screen.getByTestId('mobile-bottom-nav');
    expect(nav.className).toContain('bg-background');
    expect(nav.className).not.toContain('backdrop-blur-md');
    expect(nav.className).not.toContain('bg-background/90');
    unmountNav();

    // 2. DynamicIsland clears mobile bottom nav & desktop status bar
    const { container: islandContainer, unmount: unmountIsland } = render(
      <DynamicIsland activeRuns={2} />,
    );
    const island = islandContainer.querySelector('[data-slot="dynamic-island"]')!;
    expect(island.className).toContain('bottom-20');
    expect(island.className).toContain('md:bottom-10');
    unmountIsland();

    // 3. AppShell with unmocked matchMedia (jsdom undefined) falling back to innerWidth < 960
    Object.defineProperty(window, 'innerWidth', { configurable: true, writable: true, value: 640 });
    // @ts-expect-error simulating unmocked jsdom environment
    window.matchMedia = undefined;
    const { container: shellUnmocked, unmount: unmountShell1 } = renderShell();
    expect(screen.getByRole('button', { name: 'Menu' })).toBeInTheDocument();
    const mainEl = shellUnmocked.querySelector('main')!;
    expect(mainEl.className).toContain('pb-20');
    expect(mainEl.className).toContain('md:pb-4');
    unmountShell1();

    // 4. AppShell with window.matchMedia mocked and change event listener
    let listener: ((e: MediaQueryListEvent) => void) | null = null;
    let matches = false;
    window.matchMedia = vi.fn().mockImplementation(() => ({
      get matches() {
        return matches;
      },
      media: '(max-width: 959px)',
      onchange: null,
      addEventListener: (_ev: string, fn: (e: MediaQueryListEvent) => void) => {
        listener = fn;
      },
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }));

    renderShell();
    expect(screen.queryByRole('button', { name: 'Menu' })).not.toBeInTheDocument();

    act(() => {
      matches = true;
      listener?.({ matches: true } as MediaQueryListEvent);
    });
    expect(screen.getByRole('button', { name: 'Menu' })).toBeInTheDocument();
  });
});
