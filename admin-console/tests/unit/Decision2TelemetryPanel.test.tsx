import { describe, expect, it, vi, beforeEach } from 'vitest';
import { render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { Decision2TelemetryPanel } from '~/components/Decision2TelemetryPanel';
import * as systemApi from '~/api/system';

vi.mock('~/api/system', async (importOriginal) => {
  const actual = await importOriginal<typeof import('~/api/system')>();
  return {
    ...actual,
    getDecisionStats: vi.fn(),
  };
});

function renderPanel() {
  const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
  return render(
    <QueryClientProvider client={qc}>
      <Decision2TelemetryPanel />
    </QueryClientProvider>,
  );
}

describe('Decision2TelemetryPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it('renders enabled telemetry KPIs and per-evaluator table', async () => {
    vi.mocked(systemApi.getDecisionStats).mockResolvedValue({
      enabled: true,
      provider: 'gemini',
      model: 'gemini-decision-2',
      requests: 42,
      succeeded: 40,
      fallbacks: 2,
      sovereign_blocked: 1,
      input_tokens: 125_000,
      total_ms: 7_200,
      avg_latency_ms: 180,
      estimated_usd: 0.0125,
      by_evaluator: [
        {
          evaluator: 'foreman_route',
          requests: 25,
          succeeded: 25,
          fallbacks: 0,
          sovereign_blocked: 0,
          input_tokens: 75_000,
          total_ms: 4_000,
          avg_latency_ms: 160,
          estimated_usd: 0.0075,
        },
        {
          evaluator: 'pr_rubric',
          requests: 17,
          succeeded: 15,
          fallbacks: 2,
          sovereign_blocked: 1,
          input_tokens: 50_000,
          total_ms: 3_200,
          avg_latency_ms: 213.3,
          estimated_usd: 0.005,
        },
        {
          evaluator: 'acp_model_tier',
          requests: 8,
          succeeded: 8,
          fallbacks: 0,
          sovereign_blocked: 0,
          input_tokens: 12_000,
          total_ms: 1_200,
          avg_latency_ms: 150,
          estimated_usd: 0.0012,
        },
      ],
    });

    renderPanel();

    await waitFor(() => {
      expect(screen.getByText('enabled')).toBeInTheDocument();
    });
    expect(screen.getByText('Google Decision 2 Telemetry')).toBeInTheDocument();
    expect(screen.getByText('180 ms')).toBeInTheDocument();
    expect(screen.getByText('125.0k')).toBeInTheDocument();
    expect(screen.getByText('foreman_route')).toBeInTheDocument();
    expect(screen.getByText('pr_rubric')).toBeInTheDocument();
    expect(screen.getByText('acp_model_tier')).toBeInTheDocument();
    expect(screen.getByText('Node / ACP')).toBeInTheDocument();
    expect(screen.getByText('sovereign blocked: 1')).toBeInTheDocument();
  });

  it('renders disabled deterministic fallback state cleanly', async () => {
    vi.mocked(systemApi.getDecisionStats).mockResolvedValue({
      enabled: false,
      provider: 'gemini',
      model: 'gemini-decision-2',
      requests: 0,
      succeeded: 0,
      fallbacks: 0,
      sovereign_blocked: 0,
      input_tokens: 0,
      total_ms: 0,
      avg_latency_ms: 0,
      estimated_usd: 0,
      by_evaluator: [],
    });

    renderPanel();

    await waitFor(() => {
      expect(screen.getByText('disabled (deterministic fallback)')).toBeInTheDocument();
    });
  });
});
