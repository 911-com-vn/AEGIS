import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import * as factories from '~/api/factories';
import * as accounts from '~/api/serviceAccounts';
import { ServiceAccountsPanel } from '~/components/ServiceAccountsPanel';

vi.mock('~/api/factories', () => ({ listFactories: vi.fn() }));
vi.mock('~/api/serviceAccounts', async (original) =>
  Object.fromEntries(Object.keys(await original<typeof accounts>()).map((k) => [k, vi.fn()])),
);

const token = { id: 'sat_1', name: 'ci', prefix: 'asa_abcdef', created_at: '2026-12-01T00:00:00Z', expires_at: '2999-01-01T00:00:00Z' };
const account: accounts.ServiceAccount = {
  id: 'svc_1', workspace_id: 'ws_1', name: 'nightly', scopes: ['work_item.read'], state: 'active', spend_limit_usd: 5, spent_usd: 1.5,
  created_by: 'usr_a', created_at: '2026-12-01T00:00:00Z', tokens: [token], assignments: [],
};

describe('ServiceAccountsPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(accounts.listServiceAccounts).mockResolvedValue({ items: [account], workspace_id: 'ws_1', scopes: ['run.read', 'work_item.read'] });
    vi.mocked(factories.listFactories).mockResolvedValue({ items: [{ id: 'fac_1', name: 'Shop' } as factories.FactorySummary] });
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <ServiceAccountsPanel />
      </QueryClientProvider>,
    );
  });

  it('creates an account with the chosen scopes and limit', async () => {
    vi.mocked(accounts.createServiceAccount).mockResolvedValue({ account });
    fireEvent.change(await screen.findByLabelText('Tên tài khoản dịch vụ'), { target: { value: 'bot' } });
    fireEvent.change(screen.getByLabelText('Hạn mức USD'), { target: { value: '0' } });
    fireEvent.click(screen.getByLabelText('run.read'));
    fireEvent.click(screen.getByText('Tạo tài khoản'));
    await waitFor(() =>
      expect(accounts.createServiceAccount).toHaveBeenCalledWith(
        expect.objectContaining({ workspace_id: 'ws_1', name: 'bot', scopes: ['run.read'], spend_limit_usd: 0 }),
      ),
    );
  });

  it('shows a new token until it is copied', async () => {
    vi.mocked(accounts.rotateServiceToken).mockResolvedValue({ ...token, token: 'asa_secret' });
    fireEvent.click(await screen.findByLabelText('Đổi token asa_abcdef'));
    expect(await screen.findByText('asa_secret')).toBeInTheDocument();
    fireEvent.click(screen.getByText('Đã chép'));
    expect(screen.queryByText('asa_secret')).toBeNull();
  });

  it('asks before it revokes, and names the account of a factory', async () => {
    fireEvent.click(await screen.findByLabelText('Thu hồi tài khoản nightly'));
    expect(accounts.updateServiceAccount).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole('button', { name: 'Thu hồi' }));
    await waitFor(() => expect(accounts.updateServiceAccount).toHaveBeenCalledWith('svc_1', { state: 'revoked' }));
    fireEvent.change(await screen.findByLabelText('Tài khoản chạy Shop'), { target: { value: 'svc_1' } });
    await waitFor(() =>
      expect(accounts.assignServiceAccount).toHaveBeenCalledWith({ target_kind: 'factory', target_id: 'fac_1', account_id: 'svc_1' }),
    );
  });
});
