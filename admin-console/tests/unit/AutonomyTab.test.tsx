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
      settings: { assigners: ['owner'], reviewers: [], daily_limit_usd: 20, max_open_prs: 5 },
      spent_today_usd: 1.5,
    });
    vi.mocked(autonomy.getReport).mockResolvedValue({ text: 'Đang chạy: 1' });
    vi.mocked(autonomy.listPublications).mockResolvedValue({
      items: [
        { work_item_id: 'wi_1', pr_number: 7, pr_url: 'https://github.com/a/b/pull/7', state: 'open', revisions: 0, card: { why: 'Fix it', risk_level: 'low' } },
        { work_item_id: 'wi_2', pr_number: 8, pr_url: 'javascript:alert(1)', state: 'merged', aftermath: 'reverted', revisions: 0, card: { why: 'Evil', risk_level: 'low' } },
      ],
    });
    vi.mocked(autonomy.listLessons).mockResolvedValue({
      items: [
        { advice: '', lesson: { id: 'les_1', state: 'candidate', kind: 'rejected', lesson: 'Ask first', evidence: '', evidence_url: '', stats: { ...stats, uses: 0 } } },
        { advice: 'retire', lesson: { id: 'les_2', state: 'active', kind: 'stuck', lesson: 'Old', evidence: '', evidence_url: '', stats } },
      ],
    });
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

  it('saves who may give work and the limits', async () => {
    fireEvent.change(await screen.findByLabelText(/Người duyệt/), { target: { value: 'owner, second' } });
    fireEvent.click(screen.getByText('Lưu'));
    await waitFor(() =>
      expect(autonomy.saveAutonomy).toHaveBeenCalledWith('fac_1', {
        assigners: ['owner'], reviewers: ['owner', 'second'], daily_limit_usd: 20, max_open_prs: 5,
      }),
    );
  });

  it('links to GitHub and to nothing else', async () => {
    expect((await screen.findByText('#7 Fix it')).closest('a')).toHaveAttribute('href', 'https://github.com/a/b/pull/7');
    expect(screen.getByText('Evil').closest('a')).toBeNull();
    expect(screen.getByText(/đã bị hoàn tác/)).toBeInTheDocument();
  });
});
