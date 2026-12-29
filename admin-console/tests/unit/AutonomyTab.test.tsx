import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { AutonomyTab } from '~/components/factory/AutonomyTab';
import * as autonomy from '~/api/autonomy';

vi.mock('~/api/autonomy');

const stats = { uses: 20, passed: 10, held_out: 4, held_out_passed: 3, merged_items: 0 };

describe('AutonomyTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(autonomy.getAutonomy).mockResolvedValue({
      settings: { assigners: ['owner'], reviewers: [], daily_limit_usd: 20, max_open_prs: 5,
        acceptance: { auto: true, sources: [], paths: ['docs/**'], max_risk: 'low', max_open: 5, max_total: 0, expires_at: null, accepted: 2 } },
      spent_today_usd: 1.5,
    });
    vi.mocked(autonomy.getReport).mockResolvedValue({ text: 'Đang chạy: 1' });
    vi.mocked(autonomy.listProposals).mockResolvedValue({
      items: [
        { id: 'prop_1', source: 'scan-bugs', title: 'Total is wrong', body: 'It says 5.', files: ['a.go'], evidence: 'a.go:7 return 5', risk: 'medium', state: 'waiting', waiting_for: 'risk', created_at: '2026-12-29T01:00:00Z' },
        { id: 'prop_2', source: 'scan-bugs', title: 'Old one', body: '', files: [], evidence: '', risk: 'low', state: 'accepted', decided_by: 'policy', work_item_id: 'wi_9', created_at: '2026-12-28T01:00:00Z' },
      ],
    });
    vi.mocked(autonomy.decideProposal).mockResolvedValue({} as autonomy.Proposal);
    vi.mocked(autonomy.listPublications).mockResolvedValue({
      items: [
        { work_item_id: 'wi_1', pr_number: 7, pr_url: 'https://github.com/a/b/pull/7', state: 'open', revisions: 0, card: { why: 'Fix it', risk_level: 'low' } },
        { work_item_id: 'wi_2', pr_number: 8, pr_url: 'javascript:alert(1)', state: 'merged', aftermath: 'reverted', revisions: 0, card: { why: 'Evil', risk_level: 'low' } },
      ],
    });
    vi.mocked(autonomy.listLessons).mockResolvedValue({
      items: [
        { advice: '', lesson: { id: 'les_1', state: 'candidate', kind: 'rejected', lesson: 'Ask first', evidence: '', evidence_url: '', stats: { ...stats, uses: 0 } } },
        { advice: 'retire', lesson: { id: 'les_2', state: 'active', kind: 'stuck', lesson: 'Old', evidence: '', evidence_url: '', retire_proposed: 'unused', stats } },
      ],
    });
    vi.mocked(autonomy.listEngineOutages).mockResolvedValue({
      items: [
        { engine: 'claude', confirmed: true, until: '2026-12-29T12:00:00Z', reset_known: true, message: "You've hit your limit", waiting: 4 },
        { engine: 'codex', confirmed: false, until: '2026-12-29T11:00:00Z', reset_known: false, message: '', waiting: 1 },
      ],
    });
    vi.mocked(autonomy.clearEngineOutage).mockResolvedValue({});
    vi.mocked(autonomy.saveAutonomy).mockImplementation(async (_id, settings) => ({ settings }));
    vi.mocked(autonomy.decideLesson).mockResolvedValue({});
    render(
      <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
        <AutonomyTab factoryId="fac_1" />
      </QueryClientProvider>,
    );
  });

  it('approves a lesson in the words of the person', async () => {
    fireEvent.change(await screen.findByLabelText('Nội dung bài học'), { target: { value: 'Ask the owner first ' } });
    fireEvent.click(screen.getByText('Dùng bài học này'));
    await waitFor(() => expect(autonomy.decideLesson).toHaveBeenCalledWith('fac_1', 'les_1', 'active', 'Ask the owner first'));
    expect(screen.getByText('Chưa thấy tác dụng, nên loại')).toBeInTheDocument();
    expect(screen.getByText(/10\/20 khi có bài học, 3\/4 khi không có/)).toBeInTheDocument();
  });

  it('keeps a lesson that the curator would retire', async () => {
    fireEvent.click(await screen.findByText('Giữ lại'));
    expect(screen.getByText('Lâu không dùng, nên loại')).toBeInTheDocument();
    await waitFor(() => expect(autonomy.decideLesson).toHaveBeenCalledWith('fac_1', 'les_2', 'active', 'Old'));
  });

  it('saves who may give work and the limits', async () => {
    fireEvent.change(await screen.findByLabelText(/Người duyệt/), { target: { value: 'owner, second' } });
    fireEvent.click(screen.getByText('Lưu'));
    await waitFor(() =>
      expect(autonomy.saveAutonomy).toHaveBeenCalledWith('fac_1', {
        assigners: ['owner'], reviewers: ['owner', 'second'], daily_limit_usd: 20, max_open_prs: 5,
      }),
    );
  });

  it('refuses a proposal only with a reason, and accepts one', async () => {
    expect(await screen.findByText('a.go:7 return 5')).toBeInTheDocument();
    expect(screen.getByText(/Rủi ro cao hơn mức được tự nhận/)).toBeInTheDocument();
    expect(screen.getByText(/Chính sách tự nhận · wi_9/)).toBeInTheDocument();
    const refuse = screen.getByRole('button', { name: 'Từ chối' });
    expect(refuse).toBeDisabled();
    fireEvent.change(screen.getByLabelText('Lý do cho Total is wrong'), { target: { value: ' on purpose ' } });
    fireEvent.click(refuse);
    await waitFor(() => expect(autonomy.decideProposal).toHaveBeenCalledWith('fac_1', 'prop_1', 'refused', 'on purpose'));
    fireEvent.click(screen.getByText('Nhận việc này'));
    await waitFor(() => expect(autonomy.decideProposal).toHaveBeenCalledWith('fac_1', 'prop_1', 'accepted', 'on purpose'));
  });

  it('saves the policy, and nothing else with it', async () => {
    fireEvent.change(await screen.findByLabelText(/Tổng số lần tự nhận/), { target: { value: '20' } });
    fireEvent.change(screen.getByLabelText(/Hết hạn/), { target: { value: '2027-01-31' } });
    fireEvent.click(screen.getByText('Lưu chính sách'));
    await waitFor(() =>
      expect(autonomy.saveAutonomy).toHaveBeenCalledWith('fac_1', {
        assigners: ['owner'], reviewers: [], daily_limit_usd: 20, max_open_prs: 5,
        acceptance: { auto: true, sources: [], paths: ['docs/**'], max_risk: 'low', max_open: 5, max_total: 20, expires_at: '2027-01-31T23:59:59Z' },
      }),
    );
  });

  it('shows which engine is out until when, and clears it', async () => {
    expect(await screen.findByText(/Cả workspace đang chờ engine này\.\s+Số việc đang chờ: 4/)).toBeInTheDocument();
    expect(screen.getByText(/^Mở lại lúc .*2026/)).toBeInTheDocument();
    expect(screen.getByText(/Không rõ giờ mở lại, thử lại lúc/)).toBeInTheDocument();
    fireEvent.click(screen.getAllByText('Chạy lại ngay')[1]!);
    await waitFor(() => expect(autonomy.clearEngineOutage).toHaveBeenCalledWith('fac_1', 'codex'));
  });

  it('links to GitHub and to nothing else', async () => {
    expect((await screen.findByText('#7 Fix it')).closest('a')).toHaveAttribute('href', 'https://github.com/a/b/pull/7');
    expect(screen.getByText('Evil').closest('a')).toBeNull();
    expect(screen.getByText(/đã bị hoàn tác/)).toBeInTheDocument();
  });
});
