import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Decision2TelemetryPanel } from '~/components/Decision2TelemetryPanel';
import * as systemApi from '~/api/system';

vi.mock('~/api/system', async (importOriginal) => ({
  ...(await importOriginal<typeof import('~/api/system')>()),
  getDecisionStats: vi.fn(),
}));

const row = (evaluator: string) => ({
  evaluator, requests: 1, succeeded: 1, fallbacks: 0, sovereign_blocked: 0,
  input_tokens: 1_000, total_ms: 100, avg_latency_ms: 100, estimated_usd: 0.0001,
});

async function renderPanel() {
  vi.mocked(systemApi.getDecisionStats).mockResolvedValue({
    enabled: true, provider: 'gemini', model: 'gemini-decision-2',
    requests: 4, succeeded: 4, fallbacks: 0, sovereign_blocked: 0,
    input_tokens: 4_000, total_ms: 400, avg_latency_ms: 100, estimated_usd: 0.0004,
    by_evaluator: [row('node_rank_candidates'), row('acp_model_tier'), row('injection_guard'), row('foreman_route')],
  });
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  render(<QueryClientProvider client={qc}><Decision2TelemetryPanel /></QueryClientProvider>);
  await waitFor(() => expect(screen.getByText('enabled')).toBeInTheDocument());
}

describe('Decision2TelemetryPanel plane filters', () => {
  it('renders every evaluator row under All with per-plane counts', async () => {
    await renderPanel();
    for (const name of ['node_rank_candidates', 'acp_model_tier', 'injection_guard', 'foreman_route']) {
      expect(screen.getByText(name)).toBeInTheDocument();
    }
    expect(screen.getByRole('button', { name: 'All (4)' })).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByRole('button', { name: 'Node / ACP (2)' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Knowledge (0)' })).toBeInTheDocument();
  });

  it('filters rows to the selected plane', async () => {
    await renderPanel();
    fireEvent.click(screen.getByRole('button', { name: /Node \/ ACP/ }));
    expect(screen.getByText('node_rank_candidates')).toBeInTheDocument();
    expect(screen.getByText('acp_model_tier')).toBeInTheDocument();
    expect(screen.queryByText('injection_guard')).not.toBeInTheDocument();
    expect(screen.queryByText('foreman_route')).not.toBeInTheDocument();
  });

  it('shows the empty-state row for a plane with no evaluators', async () => {
    await renderPanel();
    fireEvent.click(screen.getByRole('button', { name: /Knowledge/ }));
    expect(screen.getByText('No evaluators recorded for this plane yet.')).toBeInTheDocument();
    expect(screen.queryByText('node_rank_candidates')).not.toBeInTheDocument();
  });
});
