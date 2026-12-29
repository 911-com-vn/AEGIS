import { beforeEach, describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { ApiError } from '~/api/client';
import * as playbooks from '~/api/playbooks';
import { Markdown } from '~/components/Markdown';
import { PlaybooksPanel } from '~/components/PlaybooksPanel';

vi.mock('~/api/playbooks', async (original) => {
  const real = await original<typeof playbooks>();
  return { ...Object.fromEntries(Object.keys(real).map((k) => [k, vi.fn()])), conflictRevision: real.conflictRevision };
});

const space = { factoryId: 'fac_1' };
const revision = (n: number, content: string) => ({
  path: 'a.md', revision: n, current_revision: n, content, deleted: false, author: 'usr_a', comment: '', created_at: '2026-12-29T00:00:00Z',
});
const conflict = (n: number) => new ApiError(409, `409 Conflict: {"current_revision":${n},"deleted":false,"error":"revision_conflict"}`);

function show(canEdit: boolean) {
  vi.mocked(playbooks.listPlaybooks).mockResolvedValue({
    can_edit: canEdit,
    items: [{ path: 'a.md', revision: 1, deleted: false, title: 'Title', first_line: 'First', author: 'usr_a', updated_at: '2026-12-29T00:00:00Z' }],
  });
  render(
    <QueryClientProvider client={new QueryClient({ defaultOptions: { queries: { retry: false } } })}>
      <PlaybooksPanel space={space} />
    </QueryClientProvider>,
  );
}

describe('PlaybooksPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    vi.mocked(playbooks.getPlaybook).mockImplementation(async (_s, _p, n = 0) => ({ page: n === 2 ? revision(2, 'theirs') : revision(1, 'start') }));
    vi.mocked(playbooks.diffPlaybook).mockResolvedValue({ lines: [{ op: '-', text: 'start' }, { op: '+', text: 'theirs' }] });
    vi.mocked(playbooks.listProposals).mockResolvedValue({ items: [] });
  });

  it('keeps the draft on a conflict and saves on top of the other revision after the merge', async () => {
    vi.mocked(playbooks.savePlaybook).mockRejectedValueOnce(conflict(2)).mockResolvedValueOnce({ page: revision(3, 'x') });
    show(true);
    fireEvent.click(await screen.findByText('Title'));
    fireEvent.click(await screen.findByText('Sửa'));
    const draft = screen.getByLabelText('Nội dung trang');
    fireEvent.change(draft, { target: { value: 'mine' } });
    fireEvent.click(screen.getByText('Lưu'));
    expect(await screen.findByRole('alert')).toHaveTextContent('bản 2, còn bạn sửa từ bản 1');
    expect(await screen.findByLabelText('Nội dung bản 2')).toHaveValue('theirs');
    expect(draft).toHaveValue('mine');
    expect(screen.getByText('Lưu')).toBeDisabled();
    fireEvent.change(draft, { target: { value: 'mine and theirs' } });
    fireEvent.click(screen.getByText(/Đã gộp xong/));
    fireEvent.click(screen.getByText('Lưu'));
    await waitFor(() =>
      expect(playbooks.savePlaybook).toHaveBeenLastCalledWith(space, { path: 'a.md', base_revision: 2, content: 'mine and theirs', comment: '' }),
    );
  });

  it('asks for a merge before an outdated proposal can be approved', async () => {
    vi.mocked(playbooks.listProposals).mockResolvedValue({
      items: [{
        proposal: { id: 'pbp_1', path: 'a.md', base_revision: 1, current_revision: 2, content: 'proposed', why: 'Because', proposed_by: 'agt_1', created_at: '2026-12-29T00:00:00Z' },
        diff: [{ op: '+', text: 'proposed' }],
      }],
    });
    vi.mocked(playbooks.approveProposal).mockResolvedValue({ page: revision(3, 'x') });
    show(true);
    expect(await screen.findByText('Trang đã đổi sau đề xuất')).toBeInTheDocument();
    expect(screen.queryByText('Duyệt')).toBeNull();
    fireEvent.click(await screen.findByText('Gộp rồi duyệt'));
    await screen.findByLabelText('Nội dung bản 2');
    fireEvent.click(screen.getByText(/Đã gộp xong/));
    fireEvent.click(screen.getByText('Duyệt bản này'));
    await waitFor(() => expect(playbooks.approveProposal).toHaveBeenCalledWith(space, 'pbp_1', { base_revision: 2, content: 'proposed' }));
  });

  it('offers no change to a reader', async () => {
    show(false);
    fireEvent.click(await screen.findByText('Title'));
    expect(await screen.findByText('start')).toBeInTheDocument();
    for (const name of ['Sửa', 'Xóa', 'Trang mới']) expect(screen.queryByText(name)).toBeNull();
  });
});

describe('Markdown', () => {
  it('shows HTML as text and follows only web links', () => {
    const { container } = render(
      <Markdown text={'# Head\n\n<img src=x onerror=alert(1)> **bold** [ok](https://a.example) [bad](javascript:alert(1)) [also](data:text/html,x)\n\n- one\n- two\n\n```\n<script>x</script>\n```'} />,
    );
    expect(screen.getByRole('heading', { name: 'Head' })).toBeInTheDocument();
    expect(container.querySelector('img, script')).toBeNull();
    expect(container.textContent).toContain('<img src=x onerror=alert(1)>');
    expect(container.textContent).toContain('<script>x</script>');
    expect([...container.querySelectorAll('a')].map((a) => a.getAttribute('href'))).toEqual(['https://a.example']);
    expect(container.querySelectorAll('li')).toHaveLength(2);
  });
});
